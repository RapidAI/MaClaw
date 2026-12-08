package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/clientsecurity"
)

// MaxAgentIterationsCap is the hard safety ceiling for agent loops.
const MaxAgentIterationsCap = 300

// MinAgentIterations is the minimum allowed value for agent loops.
const MinAgentIterations = 30

// EffectiveMaxIterations returns the effective max iterations value.
// This is the SINGLE SOURCE OF TRUTH for converting a configured value
// to an effective value. All GetMaxIterations() implementations and
// the RunLoop fallback should use this function.
//
// Rules:
//   - configured <= 0: returns MaxAgentIterationsCap (300)
//   - configured < MinAgentIterations: returns MinAgentIterations (30)
//   - configured > MaxAgentIterationsCap: returns MaxAgentIterationsCap (300)
//   - otherwise: returns configured
func EffectiveMaxIterations(configured int) int {
	if configured <= 0 {
		return MaxAgentIterationsCap
	}
	if configured < MinAgentIterations {
		return MinAgentIterations
	}
	if configured > MaxAgentIterationsCap {
		return MaxAgentIterationsCap
	}
	return configured
}

// ConfigSection describes a group of related configuration keys.
type ConfigSection struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Keys        []ConfigKeySchema `json:"keys"`
}

// ConfigKeySchema describes a single configuration key within a section.
type ConfigKeySchema struct {
	Key         string   `json:"key"`
	Description string   `json:"description"`
	Type        string   `json:"type"` // string/bool/int/enum/list
	Default     string   `json:"default,omitempty"`
	ValidValues []string `json:"valid_values,omitempty"` // for enum type
}

// ConfigChange represents a single configuration modification.
type ConfigChange struct {
	Section string `json:"section"`
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// ImportReport summarises the result of a configuration import.
type ImportReport struct {
	Applied  int      `json:"applied"`
	Skipped  int      `json:"skipped"`
	Warnings []string `json:"warnings"`
}

// Manager provides structured read/write access to AppConfig.
type Manager struct {
	store  ConfigStore
	schema []ConfigSection
}

type defaultLaunchModeSetter interface {
	SetDefaultLaunchMode(mode string) error
}

func isDefaultLaunchModeChange(section, key string) bool {
	return strings.EqualFold(section, "remote") && strings.EqualFold(key, "default_launch_mode")
}

// NewManager creates a Manager and initialises its schema.
func NewManager(store ConfigStore) *Manager {
	m := &Manager{store: store}
	m.initSchema()
	return m
}

// sensitiveKeys lists config keys whose values must be masked in output.
var sensitiveKeys = map[string]bool{
	"api_key":              true,
	"maclaw_llm_key":       true,
	"remote_machine_token": true,
	"proxy_password":       true,
}

// isSensitiveKey returns true when the key name refers to a secret value.
func isSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	if sensitiveKeys[k] {
		return true
	}
	return strings.Contains(k, "api_key") || strings.Contains(k, "token") || strings.Contains(k, "password")
}

// maskSensitive masks a sensitive value, showing first 4 and last 4 chars.
func maskSensitive(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= 8 {
		return "****"
	}
	return value[:4] + "****" + value[len(value)-4:]
}

// maskIfSensitive returns the value masked when the key is sensitive.
func maskIfSensitive(key, value string) string {
	if isSensitiveKey(key) {
		return maskSensitive(value)
	}
	return value
}

// ---------------------------------------------------------------------------
// GetConfig reads the specified section's configuration values.
// ---------------------------------------------------------------------------

func (m *Manager) GetConfig(section string, unmasked ...bool) (string, error) {
	raw := len(unmasked) > 0 && unmasked[0]
	cfg, err := m.store.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("failed to load config: %w", err)
	}

	sec := strings.TrimSpace(strings.ToLower(section))
	if sec == "" || sec == "all" {
		return m.configOverview(cfg), nil
	}

	switch sec {
	case "claude":
		return m.formatToolConfig("Claude", cfg.Claude, raw), nil
	case "codex":
		return m.formatToolConfig("Codex", cfg.Codex, raw), nil
	case "opencode":
		return m.formatToolConfig("OpenCode", cfg.Opencode, raw), nil
	case "codebuddy":
		return m.formatToolConfig("CodeBuddy", cfg.CodeBuddy, raw), nil
	case "iflow":
		return m.formatToolConfig("iFlow", cfg.IFlow, raw), nil
	case "kilo":
		return m.formatToolConfig("Kilo", cfg.Kilo, raw), nil
	case "remote":
		return m.formatRemoteConfig(cfg, raw), nil
	case "projects":
		return m.formatProjectsConfig(cfg), nil
	case "maclaw_llm":
		return m.formatMaclawLLMConfig(cfg, raw), nil
	case "maclaw_role":
		return m.formatMaclawRoleConfig(cfg), nil
	case "proxy":
		return m.formatProxyConfig(cfg, raw), nil
	case "general":
		return m.formatGeneralConfig(cfg), nil
	case "power":
		return m.formatPowerConfig(cfg), nil
	case "qqbot":
		return m.formatQQBotConfig(cfg, raw), nil
	case "telegram":
		return m.formatTelegramConfig(cfg, raw), nil
	case "skillmarket":
		return m.formatSkillMarketConfig(cfg), nil
	default:
		return "", fmt.Errorf("unknown config section: %s", section)
	}
}

func (m *Manager) configOverview(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("=== 配置概览 ===\n")
	b.WriteString(fmt.Sprintf("当前工具: %s\n", cfg.ActiveTool))
	b.WriteString(fmt.Sprintf("语言: %s\n", cfg.Language))
	b.WriteString(fmt.Sprintf("项目数量: %d\n", len(cfg.Projects)))
	b.WriteString(fmt.Sprintf("远程模式: %v\n", cfg.RemoteEnabled))
	b.WriteString(fmt.Sprintf("Maclaw LLM: %s\n", cfg.MaclawLLMModel))
	roleName := cfg.MaclawRoleName
	if roleName == "" {
		roleName = "MaClaw"
	}
	b.WriteString(fmt.Sprintf("MaClaw 角色: %s\n", roleName))
	b.WriteString(fmt.Sprintf("Claude 当前模型: %s\n", cfg.Claude.CurrentModel))
	b.WriteString(fmt.Sprintf("Codex 当前模型: %s\n", cfg.Codex.CurrentModel))
	b.WriteString(fmt.Sprintf("QQ Bot: %v\n", cfg.QQBotEnabled))
	return b.String()
}

func (m *Manager) formatToolConfig(name string, tc corelib.ToolConfig, raw bool) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("=== %s 配置 ===\n", name))
	b.WriteString(fmt.Sprintf("当前模型: %s\n", tc.CurrentModel))
	for _, model := range tc.Models {
		apiKey := model.ApiKey
		if !raw {
			apiKey = maskIfSensitive("api_key", apiKey)
		}
		b.WriteString(fmt.Sprintf("  - %s: model_id=%s, url=%s, api_key=%s\n",
			model.ModelName, model.ModelId, model.ModelUrl, apiKey))
	}
	return b.String()
}

func (m *Manager) formatRemoteConfig(cfg corelib.AppConfig, raw bool) string {
	var b strings.Builder
	b.WriteString("=== 远程设置 ===\n")
	b.WriteString(fmt.Sprintf("remote_enabled: %v\n", cfg.RemoteEnabled))
	b.WriteString(fmt.Sprintf("remote_hub_url: %s\n", cfg.RemoteHubURL))
	b.WriteString(fmt.Sprintf("remote_email: %s\n", cfg.RemoteEmail))
	b.WriteString(fmt.Sprintf("remote_machine_id: %s\n", cfg.RemoteMachineID))
	token := cfg.RemoteMachineToken
	if !raw {
		token = maskSensitive(token)
	}
	b.WriteString(fmt.Sprintf("remote_machine_token: %s\n", token))
	b.WriteString(fmt.Sprintf("remote_heartbeat_sec: %d\n", cfg.RemoteHeartbeatSec))
	return b.String()
}

func (m *Manager) formatProjectsConfig(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("=== 项目列表 ===\n")
	b.WriteString(fmt.Sprintf("当前项目 ID: %s\n", cfg.CurrentProject))
	for _, p := range cfg.Projects {
		b.WriteString(fmt.Sprintf("  - %s (%s): path=%s, yolo=%v\n", p.Name, p.Id, p.Path, p.YoloMode))
	}
	return b.String()
}

func (m *Manager) formatMaclawLLMConfig(cfg corelib.AppConfig, raw bool) string {
	var b strings.Builder
	b.WriteString("=== Maclaw LLM 配置 ===\n")
	b.WriteString(fmt.Sprintf("maclaw_llm_url: %s\n", cfg.MaclawLLMUrl))
	llmKey := cfg.MaclawLLMKey
	if !raw {
		llmKey = maskSensitive(llmKey)
	}
	b.WriteString(fmt.Sprintf("maclaw_llm_key: %s\n", llmKey))
	b.WriteString(fmt.Sprintf("maclaw_llm_model: %s\n", cfg.MaclawLLMModel))
	proto := cfg.MaclawLLMProtocol
	if proto == "" {
		proto = "openai"
	}
	b.WriteString(fmt.Sprintf("maclaw_llm_protocol: %s\n", proto))
	b.WriteString(fmt.Sprintf("maclaw_llm_context_length: %d\n", cfg.MaclawLLMContextLength))
	b.WriteString(fmt.Sprintf("maclaw_llm_current_provider: %s\n", cfg.MaclawLLMCurrentProvider))
	maxIter := cfg.MaclawAgentMaxIterations
	switch {
	case maxIter > 0:
		b.WriteString(fmt.Sprintf("maclaw_agent_max_iterations: %d\n", maxIter))
	default:
		b.WriteString(fmt.Sprintf("maclaw_agent_max_iterations: %d (default)\n", MaxAgentIterationsCap))
	}
	return b.String()
}

func (m *Manager) formatMaclawRoleConfig(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("=== MaClaw 角色配置 ===\n")
	name := cfg.MaclawRoleName
	if name == "" {
		name = "MaClaw"
	}
	desc := cfg.MaclawRoleDescription
	if desc == "" {
		desc = corelib.DefaultMaclawRoleDescription
	}
	b.WriteString(fmt.Sprintf("maclaw_role_name: %s\n", name))
	b.WriteString(fmt.Sprintf("maclaw_role_description: %s\n", desc))
	return b.String()
}

func (m *Manager) formatProxyConfig(cfg corelib.AppConfig, raw bool) string {
	var b strings.Builder
	b.WriteString("=== 代理设置 ===\n")
	b.WriteString(fmt.Sprintf("default_proxy_enabled: %v\n", cfg.DefaultProxyEnabled))
	b.WriteString(fmt.Sprintf("default_proxy_protocol: %s\n", cfg.DefaultProxyProtocol))
	b.WriteString(fmt.Sprintf("default_proxy_host: %s\n", cfg.DefaultProxyHost))
	b.WriteString(fmt.Sprintf("default_proxy_port: %s\n", cfg.DefaultProxyPort))
	b.WriteString(fmt.Sprintf("default_proxy_username: %s\n", cfg.DefaultProxyUsername))
	pwd := cfg.DefaultProxyPassword
	if !raw {
		pwd = maskSensitive(pwd)
	}
	b.WriteString(fmt.Sprintf("default_proxy_password: %s\n", pwd))
	b.WriteString(fmt.Sprintf("default_proxy_bypass: %s\n", cfg.DefaultProxyBypass))
	b.WriteString(fmt.Sprintf("default_proxy_scope_maclaw: %v\n", cfg.DefaultProxyScopeMaclaw))
	b.WriteString(fmt.Sprintf("default_proxy_scope_agent: %v\n", cfg.DefaultProxyScopeAgent))
	return b.String()
}

func (m *Manager) formatGeneralConfig(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("=== 通用设置 ===\n")
	b.WriteString(fmt.Sprintf("language: %s\n", cfg.Language))
	b.WriteString(fmt.Sprintf("power_optimization: %v\n", cfg.PowerOptimization))
	b.WriteString(fmt.Sprintf("screen_dim_timeout_min: %d\n", cfg.ScreenDimTimeoutMin))
	b.WriteString(fmt.Sprintf("bubao_retry_limit: %d\n", corelib.BubaoRetryLimitValue(cfg)))
	b.WriteString(fmt.Sprintf("bubao_title_pet_animated: %v\n", corelib.BubaoTitlePetAnimatedValue(cfg)))
	b.WriteString(fmt.Sprintf("check_update_on_startup: %v\n", cfg.CheckUpdateOnStartup))
	b.WriteString(fmt.Sprintf("silent_update_enabled: %v\n", cfg.SilentUpdateEnabled))
	b.WriteString(fmt.Sprintf("hide_startup_popup: %v\n", cfg.HideStartupPopup))
	b.WriteString(fmt.Sprintf("hide_maclaw_llm_popup: %v\n", cfg.HideMaclawLLMPopup))
	return b.String()
}

func (m *Manager) formatPowerConfig(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("=== 电源管理 ===\n")
	b.WriteString(fmt.Sprintf("power_optimization: %v\n", cfg.PowerOptimization))
	b.WriteString(fmt.Sprintf("screen_dim_timeout_min: %d\n", cfg.ScreenDimTimeoutMin))
	return b.String()
}

// ---------------------------------------------------------------------------
// UpdateConfig modifies a single configuration key and persists the change.
// Returns the old value (masked if sensitive).
// ---------------------------------------------------------------------------

func (m *Manager) UpdateConfig(section, key, value string) (string, error) {
	cfg, err := m.store.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("failed to load config: %w", err)
	}

	// default_launch_mode 已从 schema 退役，走专用 setter 路径，不参与 schema 校验。
	if isDefaultLaunchModeChange(section, key) {
		oldValue := cfg.DefaultLaunchMode
		if setter, ok := m.store.(defaultLaunchModeSetter); ok {
			if err := setter.SetDefaultLaunchMode(value); err != nil {
				return "", fmt.Errorf("failed to save config: %w", err)
			}
			return maskIfSensitive(key, oldValue), nil
		}
	}

	if err := m.validateChange(section, key, value); err != nil {
		return "", err
	}

	oldValue, err := m.applyChange(&cfg, section, key, value)
	if err != nil {
		return "", err
	}

	if err := m.store.SaveConfig(cfg); err != nil {
		return "", fmt.Errorf("failed to save config: %w", err)
	}

	return maskIfSensitive(key, oldValue), nil
}

// ---------------------------------------------------------------------------
// BatchUpdate applies multiple configuration changes atomically.
// ---------------------------------------------------------------------------

func (m *Manager) BatchUpdate(changes []ConfigChange) error {
	for _, c := range changes {
		// default_launch_mode 已退役出 schema，跳过校验
		if isDefaultLaunchModeChange(c.Section, c.Key) {
			continue
		}
		if err := m.validateChange(c.Section, c.Key, c.Value); err != nil {
			return fmt.Errorf("validation failed for %s.%s: %w", c.Section, c.Key, err)
		}
	}

	cfg, err := m.store.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	defaultLaunchMode := ""
	setter, hasDefaultLaunchModeSetter := m.store.(defaultLaunchModeSetter)
	for _, c := range changes {
		if isDefaultLaunchModeChange(c.Section, c.Key) && hasDefaultLaunchModeSetter {
			defaultLaunchMode = c.Value
			continue
		}
		if _, err := m.applyChange(&cfg, c.Section, c.Key, c.Value); err != nil {
			return fmt.Errorf("apply failed for %s.%s: %w", c.Section, c.Key, err)
		}
	}

	if err := m.store.SaveConfig(cfg); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}
	if defaultLaunchMode != "" {
		if err := setter.SetDefaultLaunchMode(defaultLaunchMode); err != nil {
			return fmt.Errorf("failed to save config: %w", err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// ExportConfig serialises the current AppConfig to JSON with sensitive fields
// masked.
// ---------------------------------------------------------------------------

func (m *Manager) ExportConfig() (string, error) {
	cfg, err := m.store.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("failed to load config: %w", err)
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to marshal config: %w", err)
	}

	var cfgMap map[string]interface{}
	if err := json.Unmarshal(raw, &cfgMap); err != nil {
		return "", fmt.Errorf("failed to unmarshal config map: %w", err)
	}

	maskMapSensitive(cfgMap)

	out, err := json.MarshalIndent(cfgMap, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal exported config: %w", err)
	}
	return string(out), nil
}

// maskMapSensitive recursively masks sensitive string values in a map.
func maskMapSensitive(m map[string]interface{}) {
	for k, v := range m {
		switch val := v.(type) {
		case string:
			m[k] = maskIfSensitive(k, val)
		case map[string]interface{}:
			maskMapSensitive(val)
		case []interface{}:
			for _, item := range val {
				if sub, ok := item.(map[string]interface{}); ok {
					maskMapSensitive(sub)
				}
			}
		}
	}
}

// machineSpecificKeys lists keys that must not be overwritten during import.
var machineSpecificKeys = map[string]bool{
	"remote_machine_id":    true,
	"remote_machine_token": true,
}

// ---------------------------------------------------------------------------
// ImportConfig parses a JSON configuration string, validates it, and merges
// it into the current config.
// ---------------------------------------------------------------------------

func (m *Manager) ImportConfig(jsonData string) (*ImportReport, error) {
	var importMap map[string]interface{}
	if err := json.Unmarshal([]byte(jsonData), &importMap); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	cfg, err := m.store.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	currentRaw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal current config: %w", err)
	}

	var currentMap map[string]interface{}
	if err := json.Unmarshal(currentRaw, &currentMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal current config: %w", err)
	}

	report := &ImportReport{}
	mergeImport(currentMap, importMap, report, "")

	mergedRaw, err := json.Marshal(currentMap)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal merged config: %w", err)
	}

	var mergedCfg corelib.AppConfig
	if err := json.Unmarshal(mergedRaw, &mergedCfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal merged config: %w", err)
	}

	if err := m.store.SaveConfig(mergedCfg); err != nil {
		return nil, fmt.Errorf("failed to save config: %w", err)
	}

	return report, nil
}

// mergeImport recursively merges importMap values into currentMap.
func mergeImport(current, incoming map[string]interface{}, report *ImportReport, prefix string) {
	for k, inVal := range incoming {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}

		if machineSpecificKeys[k] {
			report.Skipped++
			report.Warnings = append(report.Warnings, fmt.Sprintf("skipped machine-specific key: %s", fullKey))
			continue
		}
		if isHubManagedImportKey(current, k) {
			report.Skipped++
			report.Warnings = append(report.Warnings, fmt.Sprintf("skipped Hub-managed security key: %s", fullKey))
			continue
		}

		if strVal, ok := inVal.(string); ok && strings.Contains(strVal, "****") {
			report.Skipped++
			continue
		}

		curVal, exists := current[k]

		if inMap, ok := inVal.(map[string]interface{}); ok {
			if curMap, ok2 := curVal.(map[string]interface{}); ok2 {
				mergeImport(curMap, inMap, report, fullKey)
				continue
			}
			report.Skipped++
			if exists {
				report.Warnings = append(report.Warnings, fmt.Sprintf("type mismatch (expected map): %s", fullKey))
			} else {
				report.Warnings = append(report.Warnings, fmt.Sprintf("ignored unknown field: %s", fullKey))
			}
			continue
		}

		if !exists {
			report.Skipped++
			report.Warnings = append(report.Warnings, fmt.Sprintf("ignored unknown field: %s", fullKey))
			continue
		}

		current[k] = inVal
		report.Applied++
	}
}

func isHubManagedImportKey(current map[string]interface{}, key string) bool {
	centralized, _ := current["hub_security_centralized"].(bool)
	return centralized && clientsecurity.IsHubManagedSecurityConfigKey(key)
}

// GetSchema returns the full configuration schema.
func (m *Manager) GetSchema() []ConfigSection {
	return m.schema
}

// SchemaJSON serialises the schema to JSON.
func (m *Manager) SchemaJSON() (string, error) {
	data, err := json.MarshalIndent(m.schema, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ---------------------------------------------------------------------------
// validateChange checks that section/key exist in the schema and that value
// is acceptable.
// ---------------------------------------------------------------------------

func (m *Manager) validateChange(section, key, value string) error {
	sec := strings.ToLower(strings.TrimSpace(section))
	k := strings.ToLower(strings.TrimSpace(key))

	for _, s := range m.schema {
		if strings.ToLower(s.Name) != sec {
			continue
		}
		for _, ks := range s.Keys {
			if strings.ToLower(ks.Key) != k {
				continue
			}
			if ks.Type == "enum" && len(ks.ValidValues) > 0 {
				found := false
				for _, v := range ks.ValidValues {
					if strings.EqualFold(v, value) {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("invalid value %q for %s.%s; valid values: %s",
						value, section, key, strings.Join(ks.ValidValues, ", "))
				}
			}
			if ks.Type == "bool" {
				v := strings.ToLower(value)
				if v != "true" && v != "false" {
					return fmt.Errorf("invalid value %q for %s.%s; expected true or false", value, section, key)
				}
			}
			return nil
		}
		return fmt.Errorf("unknown key %q in section %q", key, section)
	}
	return fmt.Errorf("unknown section %q", section)
}

// ---------------------------------------------------------------------------
// applyChange sets a single key on the config struct and returns the old value.
// ---------------------------------------------------------------------------

func (m *Manager) applyChange(cfg *corelib.AppConfig, section, key, value string) (string, error) {
	sec := strings.ToLower(strings.TrimSpace(section))
	k := strings.ToLower(strings.TrimSpace(key))

	applyToolModel := func(tc *corelib.ToolConfig) (string, error) {
		if k == "current_model" {
			old := tc.CurrentModel
			tc.CurrentModel = value
			return old, nil
		}
		return "", fmt.Errorf("unsupported key %q for tool section %q", key, section)
	}

	switch sec {
	case "claude":
		return applyToolModel(&cfg.Claude)
	case "codex":
		return applyToolModel(&cfg.Codex)
	case "opencode":
		return applyToolModel(&cfg.Opencode)
	case "codebuddy":
		return applyToolModel(&cfg.CodeBuddy)
	case "iflow":
		return applyToolModel(&cfg.IFlow)
	case "kilo":
		return applyToolModel(&cfg.Kilo)
	case "remote":
		return m.applyRemoteChange(cfg, k, value)
	case "projects":
		return m.applyProjectsChange(cfg, k, value)
	case "maclaw_llm":
		return m.applyMaclawLLMChange(cfg, k, value)
	case "maclaw_role":
		return m.applyMaclawRoleChange(cfg, k, value)
	case "proxy":
		return m.applyProxyChange(cfg, k, value)
	case "general":
		return m.applyGeneralChange(cfg, k, value)
	case "power":
		return m.applyPowerChange(cfg, k, value)
	case "qqbot":
		return m.applyQQBotChange(cfg, k, value)
	case "telegram":
		return m.applyTelegramChange(cfg, k, value)
	case "skillmarket":
		return m.applySkillMarketChange(cfg, k, value)
	}
	return "", fmt.Errorf("unknown section %q", section)
}

func (m *Manager) applyProjectsChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "current_project":
		old := cfg.CurrentProject
		cfg.CurrentProject = value
		return old, nil
	}
	return "", fmt.Errorf("unsupported projects key %q", key)
}

func (m *Manager) applyRemoteChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "remote_enabled":
		old := fmt.Sprintf("%v", cfg.RemoteEnabled)
		cfg.RemoteEnabled = strings.EqualFold(value, "true")
		return old, nil
	case "remote_hub_url":
		old := cfg.RemoteHubURL
		cfg.RemoteHubURL = value
		return old, nil
	case "remote_email":
		old := cfg.RemoteEmail
		cfg.RemoteEmail = value
		return old, nil
	case "remote_heartbeat_sec":
		old := fmt.Sprintf("%d", cfg.RemoteHeartbeatSec)
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil {
			return "", fmt.Errorf("invalid integer value %q for remote_heartbeat_sec", value)
		}
		cfg.RemoteHeartbeatSec = corelib.NormalizeRemoteHeartbeatIntervalSec(n)
		return old, nil
	case "default_launch_mode":
		old := cfg.DefaultLaunchMode
		cfg.DefaultLaunchMode = value
		return old, nil
	}
	return "", fmt.Errorf("unsupported remote key %q", key)
}

func (m *Manager) applyMaclawLLMChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "maclaw_llm_url":
		old := cfg.MaclawLLMUrl
		cfg.MaclawLLMUrl = value
		return old, nil
	case "maclaw_llm_key":
		old := cfg.MaclawLLMKey
		cfg.MaclawLLMKey = value
		return old, nil
	case "maclaw_llm_model":
		old := cfg.MaclawLLMModel
		cfg.MaclawLLMModel = value
		return old, nil
	case "maclaw_llm_protocol":
		old := cfg.MaclawLLMProtocol
		cfg.MaclawLLMProtocol = value
		return old, nil
	case "maclaw_llm_context_length":
		old := fmt.Sprintf("%d", cfg.MaclawLLMContextLength)
		n, _ := strconv.Atoi(value)
		cfg.MaclawLLMContextLength = n
		return old, nil
	case "maclaw_llm_current_provider":
		old := cfg.MaclawLLMCurrentProvider
		cfg.MaclawLLMCurrentProvider = value
		return old, nil
	case "maclaw_agent_max_iterations":
		old := fmt.Sprintf("%d", cfg.MaclawAgentMaxIterations)
		n, err := strconv.Atoi(value)
		if err != nil {
			return "", fmt.Errorf("invalid integer value for maclaw_agent_max_iterations: %q", value)
		}
		// Use the single source of truth for value normalization.
		cfg.MaclawAgentMaxIterations = EffectiveMaxIterations(n)
		return old, nil
	}
	return "", fmt.Errorf("unsupported maclaw_llm key %q", key)
}

func (m *Manager) applyMaclawRoleChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "maclaw_role_name":
		old := cfg.MaclawRoleName
		cfg.MaclawRoleName = value
		return old, nil
	case "maclaw_role_description":
		old := cfg.MaclawRoleDescription
		cfg.MaclawRoleDescription = value
		return old, nil
	}
	return "", fmt.Errorf("unsupported maclaw_role key %q", key)
}

func (m *Manager) applyProxyChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "default_proxy_enabled":
		old := fmt.Sprintf("%v", cfg.DefaultProxyEnabled)
		cfg.DefaultProxyEnabled = value == "true"
		return old, nil
	case "default_proxy_protocol":
		old := cfg.DefaultProxyProtocol
		cfg.DefaultProxyProtocol = value
		return old, nil
	case "default_proxy_host":
		old := cfg.DefaultProxyHost
		cfg.DefaultProxyHost = value
		return old, nil
	case "default_proxy_port":
		old := cfg.DefaultProxyPort
		cfg.DefaultProxyPort = value
		return old, nil
	case "default_proxy_username":
		old := cfg.DefaultProxyUsername
		cfg.DefaultProxyUsername = value
		return old, nil
	case "default_proxy_password":
		old := cfg.DefaultProxyPassword
		cfg.DefaultProxyPassword = value
		return old, nil
	case "default_proxy_bypass":
		old := cfg.DefaultProxyBypass
		cfg.DefaultProxyBypass = value
		return old, nil
	case "default_proxy_scope_maclaw":
		old := fmt.Sprintf("%v", cfg.DefaultProxyScopeMaclaw)
		cfg.DefaultProxyScopeMaclaw = value == "true"
		return old, nil
	case "default_proxy_scope_agent":
		old := fmt.Sprintf("%v", cfg.DefaultProxyScopeAgent)
		cfg.DefaultProxyScopeAgent = value == "true"
		return old, nil
	}
	return "", fmt.Errorf("unsupported proxy key %q", key)
}

func (m *Manager) applyGeneralChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "active_tool":
		old := cfg.ActiveTool
		cfg.ActiveTool = value
		return old, nil
	case "language":
		old := cfg.Language
		cfg.Language = value
		return old, nil
	case "power_optimization":
		old := fmt.Sprintf("%v", cfg.PowerOptimization)
		cfg.PowerOptimization = strings.EqualFold(value, "true")
		return old, nil
	case "screen_dim_timeout_min":
		old := fmt.Sprintf("%d", cfg.ScreenDimTimeoutMin)
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil {
			return "", fmt.Errorf("invalid integer value %q for screen_dim_timeout_min", value)
		}
		cfg.ScreenDimTimeoutMin = n
		return old, nil
	case "bubao_retry_limit":
		old := fmt.Sprintf("%d", corelib.BubaoRetryLimitValue(*cfg))
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil {
			return "", fmt.Errorf("invalid integer value %q for bubao_retry_limit", value)
		}
		if n < 0 {
			n = 0
		}
		if n > corelib.MaxBubaoRetryLimit {
			n = corelib.MaxBubaoRetryLimit
		}
		cfg.BubaoRetryLimit = &n
		return old, nil
	case "bubao_title_pet_animated":
		old := fmt.Sprintf("%v", corelib.BubaoTitlePetAnimatedValue(*cfg))
		animated := strings.EqualFold(value, "true")
		cfg.BubaoTitlePetAnimated = &animated
		return old, nil
	case "check_update_on_startup":
		old := fmt.Sprintf("%v", cfg.CheckUpdateOnStartup)
		cfg.CheckUpdateOnStartup = strings.EqualFold(value, "true")
		return old, nil
	case "silent_update_enabled":
		old := fmt.Sprintf("%v", cfg.SilentUpdateEnabled)
		cfg.SilentUpdateEnabled = strings.EqualFold(value, "true")
		return old, nil
	case "prefer_beta_channel":
		old := fmt.Sprintf("%v", cfg.PreferBetaChannel)
		cfg.PreferBetaChannel = strings.EqualFold(value, "true")
		return old, nil
	case "hide_startup_popup":
		old := fmt.Sprintf("%v", cfg.HideStartupPopup)
		cfg.HideStartupPopup = strings.EqualFold(value, "true")
		return old, nil
	case "hide_maclaw_llm_popup":
		old := fmt.Sprintf("%v", cfg.HideMaclawLLMPopup)
		cfg.HideMaclawLLMPopup = strings.EqualFold(value, "true")
		return old, nil
	case "maclaw_debug_tool_calls":
		old := fmt.Sprintf("%v", cfg.MaclawDebugToolCalls)
		cfg.MaclawDebugToolCalls = strings.EqualFold(value, "true")
		return old, nil
	}
	return "", fmt.Errorf("unsupported general key %q", key)
}

func (m *Manager) applyPowerChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "power_optimization":
		old := fmt.Sprintf("%v", cfg.PowerOptimization)
		cfg.PowerOptimization = strings.EqualFold(value, "true")
		return old, nil
	case "screen_dim_timeout_min":
		old := fmt.Sprintf("%d", cfg.ScreenDimTimeoutMin)
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil {
			return "", fmt.Errorf("invalid integer value %q for screen_dim_timeout_min", value)
		}
		cfg.ScreenDimTimeoutMin = n
		return old, nil
	}
	return "", fmt.Errorf("unsupported power key %q", key)
}

func (m *Manager) formatQQBotConfig(cfg corelib.AppConfig, raw bool) string {
	var b strings.Builder
	b.WriteString("[QQ Bot]\n")
	b.WriteString(fmt.Sprintf("  qqbot_enabled    = %v\n", cfg.QQBotEnabled))
	b.WriteString(fmt.Sprintf("  qqbot_app_id     = %s\n", cfg.QQBotAppID))
	secret := cfg.QQBotAppSecret
	if !raw {
		secret = maskSensitive(secret)
	}
	b.WriteString(fmt.Sprintf("  qqbot_app_secret = %s\n", secret))
	b.WriteString(fmt.Sprintf("  qqbot_owner_openid = %s\n", cfg.QQBotOwnerOpenID))
	return b.String()
}

func (m *Manager) applyQQBotChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "qqbot_enabled":
		old := fmt.Sprintf("%v", cfg.QQBotEnabled)
		cfg.QQBotEnabled = strings.EqualFold(value, "true")
		return old, nil
	case "qqbot_app_id":
		old := cfg.QQBotAppID
		cfg.QQBotAppID = value
		return old, nil
	case "qqbot_app_secret":
		old := cfg.QQBotAppSecret
		cfg.QQBotAppSecret = value
		return maskIfSensitive("qqbot_app_secret", old), nil
	case "qqbot_owner_openid":
		old := cfg.QQBotOwnerOpenID
		cfg.QQBotOwnerOpenID = value
		return old, nil
	}
	return "", fmt.Errorf("unsupported qqbot key %q", key)
}

func (m *Manager) formatTelegramConfig(cfg corelib.AppConfig, raw bool) string {
	var b strings.Builder
	b.WriteString("[Telegram Bot]\n")
	b.WriteString(fmt.Sprintf("  telegram_bot_enabled     = %v\n", cfg.TelegramBotEnabled))
	token := cfg.TelegramBotToken
	if !raw {
		token = maskSensitive(token)
	}
	b.WriteString(fmt.Sprintf("  telegram_bot_token       = %s\n", token))
	b.WriteString(fmt.Sprintf("  telegram_owner_chat_id   = %s\n", cfg.TelegramBotOwnerChatID.String()))
	return b.String()
}

func (m *Manager) applyTelegramChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "telegram_bot_enabled":
		old := fmt.Sprintf("%v", cfg.TelegramBotEnabled)
		cfg.TelegramBotEnabled = strings.EqualFold(value, "true")
		return old, nil
	case "telegram_bot_token":
		old := cfg.TelegramBotToken
		cfg.TelegramBotToken = value
		return maskIfSensitive("telegram_bot_token", old), nil
	case "telegram_owner_chat_id":
		old := cfg.TelegramBotOwnerChatID.String()
		if err := cfg.TelegramBotOwnerChatID.SetString(value); err != nil {
			return "", err
		}
		return old, nil
	}
	return "", fmt.Errorf("unsupported telegram key %q", key)
}

func (m *Manager) formatSkillMarketConfig(cfg corelib.AppConfig) string {
	var b strings.Builder
	b.WriteString("[技能市场]\n")
	mode := cfg.SkillPurchaseMode
	if mode == "" {
		mode = "auto"
	}
	b.WriteString(fmt.Sprintf("  skill_purchase_mode = %s\n", mode))
	return b.String()
}

func (m *Manager) applySkillMarketChange(cfg *corelib.AppConfig, key, value string) (string, error) {
	switch key {
	case "skill_purchase_mode":
		old := cfg.SkillPurchaseMode
		if old == "" {
			old = "auto"
		}
		cfg.SkillPurchaseMode = value
		return old, nil
	}
	return "", fmt.Errorf("unsupported skillmarket key %q", key)
}

// ---------------------------------------------------------------------------
// initSchema initialises the full configuration schema.
// ---------------------------------------------------------------------------

func (m *Manager) initSchema() {
	m.schema = []ConfigSection{
		{
			Name:        "projects",
			Description: "项目管理",
			Keys: []ConfigKeySchema{
				{Key: "current_project", Description: "当前活跃项目 ID", Type: "string"},
			},
		},
		{
			Name:        "remote",
			Description: "远程连接设置",
			Keys: []ConfigKeySchema{
				{Key: "remote_enabled", Description: "是否启用远程模式", Type: "bool", Default: "false"},
				{Key: "remote_hub_url", Description: "Hub 服务器地址", Type: "string"},
				{Key: "remote_email", Description: "远程账户邮箱", Type: "string"},
				{Key: "remote_heartbeat_sec", Description: "心跳间隔（秒）", Type: "int", Default: "30"},
			},
		},
		{
			Name:        "proxy",
			Description: "代理设置",
			Keys: []ConfigKeySchema{
				{Key: "default_proxy_enabled", Description: "启用代理", Type: "bool"},
				{Key: "default_proxy_protocol", Description: "代理协议 (http/https/socks5)", Type: "string"},
				{Key: "default_proxy_host", Description: "默认代理主机地址", Type: "string"},
				{Key: "default_proxy_port", Description: "默认代理端口", Type: "string"},
				{Key: "default_proxy_username", Description: "默认代理用户名", Type: "string"},
				{Key: "default_proxy_password", Description: "默认代理密码", Type: "string"},
				{Key: "default_proxy_bypass", Description: "绕过地址列表 (分号分隔)", Type: "string"},
				{Key: "default_proxy_scope_maclaw", Description: "代理范围: MacClaw", Type: "bool"},
				{Key: "default_proxy_scope_agent", Description: "代理范围: 智能体", Type: "bool"},
			},
		},
		{
			Name:        "maclaw_llm",
			Description: "Maclaw LLM 配置",
			Keys: []ConfigKeySchema{
				{Key: "maclaw_llm_url", Description: "Maclaw LLM 服务地址", Type: "string"},
				{Key: "maclaw_llm_key", Description: "Maclaw LLM API 密钥", Type: "string"},
				{Key: "maclaw_llm_model", Description: "Maclaw LLM 模型名称", Type: "string"},
				{Key: "maclaw_llm_context_length", Description: "LLM 上下文长度 (tokens)，0=默认110000", Type: "int", Default: "0"},
				{Key: "maclaw_llm_current_provider", Description: "当前 LLM 提供商", Type: "string"},
				{Key: "maclaw_agent_max_iterations", Description: "Agent 最大推理轮次（30-300，默认300）", Type: "int", Default: "300"},
				{Key: "llm_trajectory_logging", Description: "记录 LLM 交互 trajectory（用于模型训练）", Type: "bool", Default: "true"},
			},
		},
		{
			Name:        "maclaw_role",
			Description: "MaClaw 角色配置",
			Keys: []ConfigKeySchema{
				{Key: "maclaw_role_name", Description: "Agent 角色名称", Type: "string", Default: "MaClaw"},
				{Key: "maclaw_role_description", Description: "Agent 角色描述", Type: "string", Default: corelib.DefaultMaclawRoleDescription},
			},
		},
		{
			Name:        "general",
			Description: "通用设置",
			Keys: []ConfigKeySchema{
				{Key: "language", Description: "界面语言", Type: "enum", Default: "zh", ValidValues: []string{"zh", "en"}},
				{Key: "power_optimization", Description: "是否启用省电优化", Type: "bool", Default: "false"},
				{Key: "screen_dim_timeout_min", Description: "无操作多少分钟后熄屏（0=禁用）", Type: "int", Default: "3"},
				{Key: "bubao_retry_limit", Description: "布宝任务异常失败后的自动重试次数（0=关闭）", Type: "int", Default: "2"},
				{Key: "bubao_title_pet_animated", Description: "布宝工作台标题栏宠物是否显示动画（关闭=静止形象）", Type: "bool", Default: "true"},
				{Key: "check_update_on_startup", Description: "启动时检查更新", Type: "bool", Default: "true"},
				{Key: "silent_update_enabled", Description: "静默下载更新（安装前需确认）", Type: "bool", Default: "true"},
				{Key: "hide_startup_popup", Description: "隐藏启动弹窗", Type: "bool", Default: "false"},
				{Key: "hide_maclaw_llm_popup", Description: "隐藏MaClaw LLM未配置提示弹窗", Type: "bool", Default: "false"},
				{Key: "maclaw_debug_tool_calls", Description: "MaClaw Debug 开关：开启后显示工具调用过程", Type: "bool", Default: "false"},
			},
		},
		{
			Name:        "power",
			Description: "电源管理",
			Keys: []ConfigKeySchema{
				{Key: "power_optimization", Description: "是否启用防锁屏（远程任务运行时阻止系统锁屏）", Type: "bool", Default: "false"},
				{Key: "screen_dim_timeout_min", Description: "无操作多少分钟后熄屏节能（0=禁用）", Type: "int", Default: "3"},
			},
		},
		{
			Name:        "qqbot",
			Description: "QQ 机器人（客户端侧 WebSocket 网关）",
			Keys: []ConfigKeySchema{
				{Key: "qqbot_enabled", Description: "是否启用 QQ 机器人", Type: "bool", Default: "false"},
				{Key: "qqbot_app_id", Description: "QQ 机器人 AppID", Type: "string"},
				{Key: "qqbot_app_secret", Description: "QQ 机器人 AppSecret", Type: "string"},
				{Key: "qqbot_owner_openid", Description: "机主 C2C openid（盯人/主动推送，填写后无需先私聊）", Type: "string"},
			},
		},
		{
			Name:        "telegram",
			Description: "Telegram 机器人（客户端侧 Bot API）",
			Keys: []ConfigKeySchema{
				{Key: "telegram_bot_enabled", Description: "是否启用 Telegram 机器人", Type: "bool", Default: "false"},
				{Key: "telegram_bot_token", Description: "Telegram Bot Token", Type: "string"},
				{Key: "telegram_owner_chat_id", Description: "机主 chat_id（盯人/主动推送，填写后无需先私聊）", Type: "string"},
			},
		},
		{
			Name:        "skillmarket",
			Description: "技能市场",
			Keys: []ConfigKeySchema{
				{Key: "skill_purchase_mode", Description: "Skill获取策略：auto=免费+付费都可用，free_only=只下载免费Skill", Type: "enum", Default: "auto", ValidValues: []string{"auto", "free_only"}},
			},
		},
	}
}
