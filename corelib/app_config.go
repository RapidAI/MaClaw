package corelib

// AppConfig is the complete application configuration for MaClaw.
import (
	"encoding/json"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// DefaultMaclawRoleDescription is the identity used when no custom role
// description has been configured.
const DefaultMaclawRoleDescription = "你的全能数智伴侣MaClaw"

const (
	// DefaultBubaoRetryLimit is how many times 布宝 retries a task that
	// failed abnormally when the user has not set a limit of their own.
	DefaultBubaoRetryLimit = 2
	// MaxBubaoRetryLimit caps the configurable limit. Every retry is a real
	// run of the task, so the number has to stay small.
	MaxBubaoRetryLimit = 10
)

const (
	// DefaultBubaoMaxConcurrentTasks is 布宝's default cap on how many
	// dispatched tasks execute at the same time (P2-1). It is a conservative
	// placeholder until the operator measures the real model quota: it is
	// deliberately not copied from another product's "20".
	DefaultBubaoMaxConcurrentTasks = 4
	MinBubaoMaxConcurrentTasks     = 1
	MaxBubaoMaxConcurrentTasks     = 16
)

// NormalizeBubaoMaxConcurrentTasks clamps the configured execution cap the
// same way NormalizeSubAgentConcurrency does: unset (<=0) means the default,
// and every other value is clamped into [Min, Max].
func NormalizeBubaoMaxConcurrentTasks(n int) int {
	if n <= 0 {
		return DefaultBubaoMaxConcurrentTasks
	}
	if n < MinBubaoMaxConcurrentTasks {
		return MinBubaoMaxConcurrentTasks
	}
	if n > MaxBubaoMaxConcurrentTasks {
		return MaxBubaoMaxConcurrentTasks
	}
	return n
}

// BubaoMaxConcurrentTasksValue returns the effective cap for 布宝: the
// configured number normalized, or the default when unset.
func BubaoMaxConcurrentTasksValue(cfg AppConfig) int {
	return NormalizeBubaoMaxConcurrentTasks(cfg.BubaoMaxConcurrentTasks)
}

// BubaoQueueRestoreOnRestartValue reports whether 布宝 restores not-yet-started
// queued tasks after a restart. Nil/false keeps the explicit cancel policy:
// unfinished queued tasks are dropped, and the UI states that they are not
// kept.
func BubaoQueueRestoreOnRestartValue(cfg AppConfig) bool {
	return cfg.BubaoQueueRestoreOnRestart != nil && *cfg.BubaoQueueRestoreOnRestart
}

// BubaoRetryLimitValue returns the effective retry limit for 布宝: the
// configured number when it is set (an explicit 0 included), the default
// otherwise.
//
// An explicit 0 is a real answer, not a missing value: it means "do not retry
// on my behalf".
func BubaoRetryLimitValue(cfg AppConfig) int {
	if cfg.BubaoRetryLimit == nil {
		return DefaultBubaoRetryLimit
	}
	return *cfg.BubaoRetryLimit
}

// BubaoTitlePetAnimated reports whether the 布宝 workbench title-bar mascot
// may move. Nil and true both mean animated, so legacy configs keep today's
// behavior; an explicit false is the user's "keep her still" answer.
func BubaoTitlePetAnimatedValue(cfg AppConfig) bool {
	if cfg.BubaoTitlePetAnimated == nil {
		return true
	}
	return *cfg.BubaoTitlePetAnimated
}

// BubaoModelPairingEntry is one half of 布宝's model pairing: the provider
// (id or display name, matched against the configured provider catalog) and
// the model.
type BubaoModelPairingEntry struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Assigned reports whether this half names a provider or a model.
func (e BubaoModelPairingEntry) Assigned() bool {
	return strings.TrimSpace(e.Provider) != "" || strings.TrimSpace(e.Model) != ""
}

// BubaoModelPairingConfig is 布宝's saved assistant × task model pairing.
//
// Preset is one of quick|balanced|max|custom. The stored assistant/task
// entries are the concrete provider/model pair the operator picked from the
// configured catalog (a preset is a saved combination, not a hard-coded model
// name). A zero value (missing field) keeps the pre-pairing behavior:
// assistant follows MaclawLLMProfiles.Bubao and tasks follow the current
// provider default. Effort is deliberately absent: neither the assistant nor
// the task creation chain carries an effort field.
type BubaoModelPairingConfig struct {
	Preset    string                 `json:"preset,omitempty"`
	Assistant BubaoModelPairingEntry `json:"assistant,omitempty"`
	Task      BubaoModelPairingEntry `json:"task,omitempty"`
}

// Assigned reports whether any pairing half or preset is set.
func (p BubaoModelPairingConfig) Assigned() bool {
	return strings.TrimSpace(p.Preset) != "" || p.Assistant.Assigned() || p.Task.Assigned()
}

// BubaoPatrolConfig is 布宝's scheduled patrol (P1-4): whether it wakes up on
// its own, what it may say, how often, and over which scope. The host keeps a
// scheduler entry (Kind "bubao_patrol") in step with this object on save.
// LastRunAt / LastFactKey survive restarts so a restart neither repeats a
// report nor re-asks the model when nothing changed.
type BubaoPatrolConfig struct {
	Enabled          bool     `json:"enabled,omitempty"`
	Mode             string   `json:"mode,omitempty"`    // observe | suggest | confirm_dispatch
	Cadence          string   `json:"cadence,omitempty"` // daily@HH:MM | every N h
	Scope            string   `json:"scope,omitempty"`   // all | projects | lines
	Projects         []string `json:"projects,omitempty"`
	Lines            []string `json:"lines,omitempty"`
	CatchUpOnStartup bool     `json:"catch_up_on_startup,omitempty"`
	LastRunAt        string   `json:"last_run_at,omitempty"`
	LastFactKey      string   `json:"last_fact_key,omitempty"`
}

// UnmarshalJSON accepts both the persisted snake_case keys and the camelCase
// keys an operator or an older note may write (lastRunAt / lastFactKey /
// catchUpOnStartup). scope may also be a JSON array, which means "only these
// projects".
func (c *BubaoPatrolConfig) UnmarshalJSON(data []byte) error {
	type alias struct {
		Enabled            bool     `json:"enabled"`
		Mode               string   `json:"mode"`
		Cadence            string   `json:"cadence"`
		Scope              string   `json:"scope"`
		Projects           []string `json:"projects"`
		Lines              []string `json:"lines"`
		CatchUpOnStartup   bool     `json:"catch_up_on_startup"`
		CatchUpOnStartupCC bool     `json:"catchUpOnStartup"`
		LastRunAt          string   `json:"last_run_at"`
		LastRunAtCC        string   `json:"lastRunAt"`
		LastFactKey        string   `json:"last_fact_key"`
		LastFactKeyCC      string   `json:"lastFactKey"`
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var scopeProjects []string
	if rawScope, ok := raw["scope"]; ok {
		trimmed := strings.TrimSpace(string(rawScope))
		if strings.HasPrefix(trimmed, "[") {
			if err := json.Unmarshal(rawScope, &scopeProjects); err != nil {
				return err
			}
			delete(raw, "scope")
			data, _ = json.Marshal(raw)
		}
	}
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	c.Enabled = a.Enabled
	c.Mode = a.Mode
	c.Cadence = a.Cadence
	c.Scope = a.Scope
	c.Projects = a.Projects
	if len(scopeProjects) > 0 {
		c.Scope = "projects"
		c.Projects = append(c.Projects, scopeProjects...)
	}
	c.Lines = a.Lines
	c.CatchUpOnStartup = a.CatchUpOnStartup || a.CatchUpOnStartupCC
	c.LastRunAt = a.LastRunAt
	if c.LastRunAt == "" {
		c.LastRunAt = a.LastRunAtCC
	}
	c.LastFactKey = a.LastFactKey
	if c.LastFactKey == "" {
		c.LastFactKey = a.LastFactKeyCC
	}
	return nil
}

type AppConfig struct {
	// DatabaseProfiles contains non-secret data-source profiles. Credentials
	// are referenced through secret_ref and resolved by the host at runtime.
	DatabaseProfiles []database.Profile `json:"database_profiles,omitempty"`
	// MailboxAccounts are named IMAP/SMTP accounts. Passwords stay in the
	// host secret store; only keyring locators are persisted here.
	MailboxAccounts []mailbox.Account `json:"mailbox_accounts,omitempty"`
	// MailboxSignatures are shared email signatures. A mailbox may point at
	// one by id; an empty id uses the signature marked default.
	MailboxSignatures []mailbox.Signature `json:"mailbox_signatures,omitempty"`
	// DatabaseToolEnabled is the master kill switch for the shared database
	// tool. Nil means enabled (backward compatible).
	DatabaseToolEnabled *bool `json:"database_tool_enabled,omitempty"`
	// DataOntologyEnabled turns on dataset ontology tables, compile, and tools.
	// Nil and false are off. An unset field must not start ontology work.
	DataOntologyEnabled  *bool           `json:"data_ontology_enabled,omitempty"`
	Claude               ToolConfig      `json:"claude"`
	Codex                ToolConfig      `json:"codex"`
	Opencode             ToolConfig      `json:"opencode"`
	CodeBuddy            ToolConfig      `json:"codebuddy"`
	IFlow                ToolConfig      `json:"iflow"`
	Kilo                 ToolConfig      `json:"kilo"`
	Projects             []ProjectConfig `json:"projects"`
	CurrentProject       string          `json:"current_project"`
	ActiveTool           string          `json:"active_tool"`
	DefaultTool          string          `json:"default_tool"`
	DefaultToolProvider  string          `json:"default_tool_provider"`
	HideStartupPopup     bool            `json:"hide_startup_popup"`
	HideMaclawLLMPopup   bool            `json:"hide_maclaw_llm_popup"`
	ShowCodex            bool            `json:"show_codex"`
	ShowOpenCode         bool            `json:"show_opencode"`
	ShowCodeBuddy        bool            `json:"show_codebuddy"`
	ShowIFlow            bool            `json:"show_iflow"`
	ShowKilo             bool            `json:"show_kilo"`
	Language             string          `json:"language"`
	PowerOptimization    bool            `json:"power_optimization"`
	ScreenDimTimeoutMin  int             `json:"screen_dim_timeout_min"`
	WorkstationMode      bool            `json:"workstation_mode"`
	CheckUpdateOnStartup bool            `json:"check_update_on_startup"`
	SilentUpdateEnabled  bool            `json:"silent_update_enabled"`
	PreferBetaChannel    bool            `json:"prefer_beta_channel,omitempty"`
	// Environment check settings
	PauseEnvCheck    bool   `json:"pause_env_check"`
	EnvCheckDone     bool   `json:"env_check_done"`
	EnvCheckInterval int    `json:"env_check_interval"`
	LastEnvCheckTime string `json:"last_env_check_time"`
	// Proxy settings (global default)
	DefaultProxyEnabled          bool     `json:"default_proxy_enabled"`
	DefaultProxyProtocol         string   `json:"default_proxy_protocol,omitempty"` // "http", "https", "socks5"
	DefaultProxyHost             string   `json:"default_proxy_host"`
	DefaultProxyPort             string   `json:"default_proxy_port"`
	DefaultProxyUsername         string   `json:"default_proxy_username"`
	DefaultProxyPassword         string   `json:"default_proxy_password"`
	DefaultProxyBypass           string   `json:"default_proxy_bypass,omitempty"`             // semicolon-separated bypass list
	DefaultProxyScopeMaclaw      bool     `json:"default_proxy_scope_maclaw,omitempty"`       // MacClaw LLM
	DefaultProxyScopeCodingTools bool     `json:"default_proxy_scope_coding_tools,omitempty"` // coding tools (Claude / Codex / OpenCode etc.)
	DefaultProxyScopeAgent       bool     `json:"default_proxy_scope_agent,omitempty"`        // agent tools (web_search / web_fetch / public MCP / bash)
	DefaultProxyScopeServer      bool     `json:"default_proxy_scope_server,omitempty"`       // Hub / HubCenter server connections
	RemoteEnabled                bool     `json:"remote_enabled"`
	RemoteHubID                  string   `json:"remote_hub_id,omitempty"`
	RemoteHubURL                 string   `json:"remote_hub_url"`
	RemoteHubURLs                []string `json:"remote_hub_urls,omitempty"`
	RemoteHubCenterURL           string   `json:"remote_hubcenter_url"`
	RemoteHubCenterURLs          []string `json:"remote_hubcenter_urls,omitempty"`
	RemoteEmail                  string   `json:"remote_email"`
	RemoteMobile                 string   `json:"remote_mobile"`
	RemoteSN                     string   `json:"remote_sn"`
	RemoteUserID                 string   `json:"remote_user_id"`
	RemoteTenantID               string   `json:"remote_tenant_id,omitempty"`
	RemoteTenantName             string   `json:"remote_tenant_name,omitempty"`
	// CloudWorkspaceCacheEncryption keeps writer caches encrypted while they
	// are not mounted for task execution. The zero value is deliberately
	// disabled for backwards compatibility.
	CloudWorkspaceCacheEncryption bool   `json:"cloud_workspace_cache_encryption,omitempty"`
	RemoteMachineID               string `json:"remote_machine_id"`
	RemoteMachineName             string `json:"remote_machine_name,omitempty"`
	RemoteMachineToken            string `json:"remote_machine_token"`
	RemoteViewerToken             string `json:"remote_viewer_token,omitempty"`
	SkillMarketSessionToken       string `json:"skill_market_session_token,omitempty"`
	// SkillMarketSessionBaseURL is the HubCenter that issued SkillMarketSessionToken.
	// Later calls use that center. The preferred center is only the fallback
	// when this value is empty or no longer configured.
	SkillMarketSessionBaseURL string `json:"skill_market_session_base_url,omitempty"`
	RemoteHeartbeatSec        int    `json:"remote_heartbeat_sec"`
	RemoteNickname            string `json:"remote_nickname,omitempty"`
	RemoteClientID            string `json:"remote_client_id"`
	// RemoteDeviceConnectEnabled gates inbound control from same-account
	// devices (remote-control ops, remote sessions, mobile worker tasks).
	// Nil means enabled — the switch predates the field, so an unset value
	// must keep the previous behavior.
	RemoteDeviceConnectEnabled *bool `json:"remote_device_connect_enabled,omitempty"`
	// GitHubClientID overrides the built-in OAuth client_id for the GitHub
	// connection (设置 → GitHub). Empty uses the bundled device-flow app.
	GitHubClientID    string `json:"github_client_id,omitempty"`
	DefaultLaunchMode string `json:"default_launch_mode"`
	// StartupView picks the surface the app opens on: "new_task" (the new-task
	// creation page) or "bubao_workbench" (the Bubao workbench). Empty keeps
	// the default (new task) for configs written before the field.
	StartupView string `json:"startup_view,omitempty"`
	// SkydiveStopShortcut is the global accelerator that stops a live
	// Skydive session (G2). Empty keeps the default Ctrl+Shift+M.
	SkydiveStopShortcut string `json:"skydive_stop_shortcut,omitempty"`
	// SkydiveTextInputShortcut is the global accelerator that opens the
	// typed-command input window while Skydive works (G4). Empty keeps
	// the default Ctrl+Shift+Space (OpenAI's Windows default).
	SkydiveTextInputShortcut string `json:"skydive_text_input_shortcut,omitempty"`
	// SkydivePaintShortcut is the global accelerator that toggles
	// painting annotation mode while Skydive works (G6). Empty keeps
	// the default Ctrl+Shift+P.
	SkydivePaintShortcut string `json:"skydive_paint_shortcut,omitempty"`
	// SkydiveModelSpeed is the L0 model-speed setting (G7): "slow" |
	// "balanced" | "fast". Empty keeps balanced. It scales the model
	// call timeouts; it does not pick a model.
	SkydiveModelSpeed string `json:"skydive_model_speed,omitempty"`
	// SkydiveMouseSpeed is the L0 mouse-speed setting (G7): "slow" |
	// "normal" | "fast". Empty keeps normal. It sets the post-action
	// settle wait for Skydive-owned actions only.
	SkydiveMouseSpeed string `json:"skydive_mouse_speed,omitempty"`
	// SkydiveCustomInstructions is the operator's free-text instruction
	// prepended to the model prompt while Skydive works (G7). Empty
	// keeps prompts unchanged.
	SkydiveCustomInstructions string `json:"skydive_custom_instructions,omitempty"`
	// MaClaw LLM configuration
	MaclawLLMUrl             string              `json:"maclaw_llm_url"`
	MaclawLLMKey             string              `json:"maclaw_llm_key"`
	MaclawLLMModel           string              `json:"maclaw_llm_model"`
	MaclawLLMProtocol        string              `json:"maclaw_llm_protocol,omitempty"`
	MaclawLLMContextLength   int                 `json:"maclaw_llm_context_length,omitempty"`
	MaclawLLMTimeoutSec      int                 `json:"maclaw_llm_timeout_sec,omitempty"`
	AgentResponseTimeoutSec  int                 `json:"agent_response_timeout_sec,omitempty"`
	SkillRunnerTimeoutSec    int                 `json:"skill_runner_timeout_sec,omitempty"`
	MaclawLLMProviders       []MaclawLLMProvider `json:"maclaw_llm_providers,omitempty"`
	MaclawLLMCurrentProvider string              `json:"maclaw_llm_current_provider,omitempty"`
	// CloudAgentLLMProvider is the legacy 云端 Agent 全局默认模型：空 = MaClaw 官方；
	// 否则命名 maclaw_llm_providers 里的一行（优先按 ID 匹配，再按名称）。
	// Superseded by MaclawLLMProfiles.Cloud (settings → 大模型配置): the pair is
	// only read to seed a Cloud row that was never written, and PatchConfigFields
	// still accepts the keys so older builds keep working.
	CloudAgentLLMProvider string `json:"cloud_agent_llm_provider,omitempty"`
	// CloudAgentLLMModel pins the model within the default provider; empty
	// uses the provider's own default model.
	CloudAgentLLMModel string `json:"cloud_agent_llm_model,omitempty"`
	// MaclawLLMProfiles separates model selection for general assistance from
	// coding work and an optional Computer Use caption model. A nil value means
	// this is a legacy single-profile config and must be resolved lazily without
	// changing it during reads.
	MaclawLLMProfiles *MaclawLLMProfiles `json:"maclaw_llm_profiles,omitempty"`
	// CloudAgentModelPins is the per-instance model choice for cloud agents,
	// keyed by instance id (settings on the cloud task page). A pinned
	// instance is the operator's explicit choice: the 云端 Agent default
	// fan-out skips it. No credentials live here — only what the switcher
	// displays and what a partial re-push rebuilds the other slot from.
	CloudAgentModelPins map[string]CloudAgentModelPin `json:"cloud_agent_model_pins,omitempty"`
	// HubRoleModels is the last Hub service-status role_models snapshot.
	// Role rows that follow Hub read it. A local pin does not change it.
	HubRoleModels MaclawLLMHubRoleModels `json:"hub_role_models,omitempty"`
	// MaclawHubBotRoles is the tenant Bot-management role assignment Hub last
	// wrote for this MaClawSrv user. It carries no credentials; a pin names a
	// provider already listed in maclaw_llm_providers (or the official hub-llm
	// row). Empty or inherit follows MaclawLLMCurrentProvider.
	// Read only when MaclawGoLLMMode is default (or empty, for a config Hub
	// has not rewritten yet).
	MaclawHubBotRoles MaclawHubBotRoles `json:"maclaw_hub_bot_roles,omitempty"`
	// MaclawGoLLMMode is the one switch for how this MaClawSrv user picks a
	// model per bot role. "custom" uses an explicit maclaw_llm_profiles pin
	// when one is stored and otherwise the service. "default" reads
	// MaclawHubBotRoles and the current provider. Empty keeps the older
	// combined precedence so a config Hub has not rewritten still behaves as
	// it did.
	MaclawGoLLMMode string `json:"maclaw_bot_llm_mode,omitempty"`
	// DesktopBotLLMAccounts is per Hub user on this desktop: the migration
	// marker and the last bot-model view (no credentials). MaClawSrv ignores it.
	DesktopBotLLMAccounts map[string]DesktopBotLLMAccount `json:"desktop_bot_llm_accounts,omitempty"`
	LLMPromptCache        LLMPromptCacheConfig            `json:"llm_prompt_cache,omitempty"`
	// AnswerCache is retained only as the one-time migration source for legacy
	// single-bot Lansenger installations. New reply-cache policies live on each
	// LansengerBotProfile; runtime code must not use this application-wide value
	// after the profile migration has completed.
	AnswerCache          AnswerCacheConfig          `json:"answer_cache,omitempty"`
	ToolCacheMaintenance ToolCacheMaintenanceConfig `json:"tool_cache_maintenance,omitempty"`
	// SystemCleanup is the settings-page cleanup of regenerable temp files.
	// Tool update packages are one category; the older tool-cache scheduler is
	// not a second user-facing policy.
	SystemCleanup            SystemCleanupConfig `json:"system_cleanup,omitempty"`
	WebSearchProviders       []WebSearchProvider `json:"web_search_providers,omitempty"`
	WebSearchCurrentProvider string              `json:"web_search_current_provider,omitempty"`
	WebSearchStrategy        WebSearchStrategy   `json:"web_search_strategy,omitempty"`
	MaclawAgentMaxIterations int                 `json:"maclaw_agent_max_iterations,omitempty"`
	MaclawLLMThinkingMode    string              `json:"maclaw_llm_thinking_mode,omitempty"` // global: "" = auto, or low | high | max | none
	SubAgentConcurrency      int                 `json:"subagent_concurrency,omitempty"`
	SubAgentFullAccess       bool                `json:"subagent_full_access,omitempty"`
	// MaClaw Role configuration
	MaclawRoleName        string `json:"maclaw_role_name,omitempty"`
	MaclawRoleDescription string `json:"maclaw_role_description,omitempty"`
	// MIS data service configuration.
	MISData MISDataConfig `json:"mis_data,omitempty"`
	// Group Discussion configuration (current-Hub scoped collaboration).
	GroupDiscussion GroupDiscussionConfig `json:"group_discussion,omitempty"`
	// MCP Server registry
	MCPServers      []MCPServerEntry      `json:"mcp_servers,omitempty"`
	LocalMCPServers []LocalMCPServerEntry `json:"local_mcp_servers,omitempty"`
	// DesktopBotCapabilities is the MCP servers and skills every desktop bot
	// of this account may use. Hub is the writer: it pushes the account
	// document through the admin user-config API. An ordinary user GET omits
	// the field, and an ordinary user PUT keeps the stored bytes. This is
	// not a per-bot allow-list.
	DesktopBotCapabilities json.RawMessage `json:"desktop_bot_capabilities,omitempty"`
	// NL Skills
	NLSkills          []NLSkillEntry  `json:"nl_skills,omitempty"`
	SkillHubURLs      []SkillHubEntry `json:"skill_hub_urls,omitempty"`
	ExternalSkillDirs []string        `json:"external_skill_dirs,omitempty"` // user-added external skill directories
	// SkillEvolutionRepairCooldownHours is the min interval between automated
	// self-repair LLM attempts for the same skill. 0 = default (1 hour).
	SkillEvolutionRepairCooldownHours int `json:"skill_evolution_repair_cooldown_hours,omitempty"`
	// SkillEvolutionEnabled controls whether automatic post-run self-repair /
	// optimize / promote is active, and whether trajectories may publish
	// learned skills. Nil means enabled (default-on since 2026-12-19); an
	// explicit false is the operator's opt-out and survives upgrades (see
	// ApplySkillEvolutionDefaultMigration). Env kill switch
	// MACLAW_DISABLE_SKILL_EVOLUTION still overrides when set. Manual
	// manage_skill trigger_repair/trigger_optimize remain available.
	SkillEvolutionEnabled *bool `json:"skill_evolution_enabled,omitempty"`
	// SkillMaintenanceObservationEnabled controls read-only usage observation,
	// maintenance planning, and experience ingestion. Governance audit remains
	// always-on for lifecycle safety. It is independent from SkillEvolutionEnabled
	// so operators can keep evidence collection on while pausing automatic
	// repair/optimize/promote. Nil means enabled.
	SkillMaintenanceObservationEnabled *bool `json:"skill_maintenance_observation_enabled,omitempty"`
	// SkillEvolutionMaxConcurrentWorkers bounds unrelated evolution jobs. A
	// value <=0 uses the default (2); values are capped by the GUI patch path.
	SkillEvolutionMaxConcurrentWorkers int `json:"skill_evolution_max_concurrent_workers,omitempty"`
	// SkillEvolutionWorkerTimeoutSeconds bounds one background evolution job.
	// Values outside the supported range resolve to the default (180 seconds).
	SkillEvolutionWorkerTimeoutSeconds int `json:"skill_evolution_worker_timeout_seconds,omitempty"`
	// EmbedHWAccel prefers NPU when present. Nil means default true.
	// Detect-fail machines must not persist false just because NPU is absent.
	EmbedHWAccel *bool `json:"embed_hw_accel,omitempty"`
	// SkillAutoUploadEnabled controls whether skills are automatically uploaded
	// to SkillMarket once they reach the success-run threshold. Nil means
	// disabled. Independent of SkillEvolutionEnabled.
	SkillAutoUploadEnabled *bool `json:"skill_auto_upload_enabled,omitempty"`
	// SkillAutoUploadMinSuccesses is the minimum number of successful runs a
	// skill must accumulate before it is auto-uploaded to SkillMarket.
	// <=0 means use the default (3).
	SkillAutoUploadMinSuccesses int `json:"skill_auto_upload_min_successes,omitempty"`
	// Memory
	MemoryAutoCompress bool `json:"memory_auto_compress"`
	MemoryMaxBackups   int  `json:"memory_max_backups"` // 0 means use default (20)
	// Security
	SecurityPolicyMode     string   `json:"security_policy_mode,omitempty"`
	HubSecurityCentralized bool     `json:"hub_security_centralized,omitempty"`
	SandboxMode            string   `json:"sandbox_mode,omitempty"`      // "none" (default), "os", "docker"
	NetworkLevel           string   `json:"network_level,omitempty"`     // "none", "intranet", "allowlist", "full" (default)
	NetworkAllowlist       []string `json:"network_allowlist,omitempty"` // hostnames/IPs allowed when network_level="allowlist"
	YoloModeAllowed        bool     `json:"yolo_mode_allowed"`           // default true
	// ComputerUseEnabled controls desktop Computer Use tools/playbook injection.
	// Nil means default true. Independent of ScreenParsingEnabled (OmniParser YOLO weights).
	ComputerUseEnabled *bool `json:"computer_use_enabled,omitempty"`
	// CodingInteractiveAcceptance drives a freshly built console program after a
	// coding turn. Nil means default true. The console path does not read
	// ComputerUseEnabled.
	CodingInteractiveAcceptance *bool `json:"coding_interactive_acceptance,omitempty"`
	// ComputerUseTargetApps restricts computer_* interactions to windows whose title
	// contains one of these substrings. Empty means all non-blocked windows.
	ComputerUseTargetApps []string `json:"computer_use_target_apps,omitempty"`
	// ComputerUseApprovedApps is the per-app consent list. An app key
	// (computeruse.AppKeyFromTitle) is approved when it is listed here.
	ComputerUseApprovedApps []string `json:"computer_use_approved_apps,omitempty"`
	// ComputerUseRequireAppApproval turns the consent list into a gate:
	// an action on an app nobody approved is refused.
	ComputerUseRequireAppApproval bool `json:"computer_use_require_app_approval,omitempty"`
	// ComputerUseLogKeepNewest is how many newest diag/csv files to keep per kind when pruning.
	// Nil/0 means default 10.
	ComputerUseLogKeepNewest *int `json:"computer_use_log_keep_newest,omitempty"`
	// ComputerUseLogMaxAgeDays deletes Computer Use log artifacts older than this many days when pruning.
	// Nil/0 means age is ignored (only keep-newest applies).
	ComputerUseLogMaxAgeDays *int `json:"computer_use_log_max_age_days,omitempty"`
	// ComputerUseLogAutoPrune runs prune on GUI startup using keep/max-age policy.
	// Nil/false means off (default).
	ComputerUseLogAutoPrune *bool `json:"computer_use_log_auto_prune,omitempty"`
	SmartRouteEnabled       bool  `json:"smart_route_enabled"` // default true (Hub smart routing allowed)
	// SemanticToolScopeRouting controls task-scoped semantic tool planning.
	// It is independent from SmartRouteEnabled, which governs Hub message
	// routing. The zero/default policy is disabled (fail-closed).
	SemanticToolScopeRouting           SemanticToolScopeRoutingConfig `json:"semantic_tool_scope_routing,omitempty"`
	GossipEnabled                      bool                           `json:"gossip_enabled"`                  // default true (local preference, overridden by Hub)
	FileOutboundEnabled                bool                           `json:"file_outbound_enabled"`           // default true
	ImageOutboundEnabled               bool                           `json:"image_outbound_enabled"`          // default true
	SkillSourcesAllowed                []string                       `json:"skill_sources_allowed,omitempty"` // nil/empty = all; "__none__" = block all; values: "skillhub","clawhub","github","enterprise_hub","local"
	TrustedSkillPackageKeyFingerprints []string                       `json:"trusted_skill_package_key_fingerprints,omitempty"`
	CapabilityMarketPolicy             CapabilityMarketPolicy         `json:"capability_market_policy,omitempty"`
	MaclawDebugToolCalls               bool                           `json:"maclaw_debug_tool_calls,omitempty"`
	// ShowAITraceEntry shows the Trace / run-details entry on assistant
	// messages. Off is the install default; do not seed it in AppConfigDefaults.
	ShowAITraceEntry bool `json:"show_ai_trace_entry,omitempty"`
	// ShowTokenUsage shows per-turn token usage chips (the compact Turn
	// summary and the session_tokens field) under assistant chat replies.
	// Off is the install default; do not seed it in AppConfigDefaults.
	ShowTokenUsage bool `json:"show_token_usage,omitempty"`
	// ShowAppEntry controls the MaClaw Apps sidebar entry. Nil means off:
	// the mini-app entry is opt-in from the settings switch (the one
	// default-off visibility flag, unlike show_workflow_entry /
	// show_utilities_entry).
	ShowAppEntry       *bool `json:"show_app_entry,omitempty"`
	ShowWorkflowEntry  *bool `json:"show_workflow_entry,omitempty"`
	ShowUtilitiesEntry *bool `json:"show_utilities_entry,omitempty"`
	// PluginsEnabled gates the go_module plugin feature. Nil and false are
	// both off: the sidebar entry, preview mode, compile, and sidecar startup
	// stay disabled until the user explicitly turns it on. Installed sources
	// are kept on disk.
	PluginsEnabled *bool `json:"plugins_enabled,omitempty"`
	SurveyEnabled  *bool `json:"survey_enabled,omitempty"`
	// RecentTaskCount caps the sidebar "最近任务" band. Nil uses the frontend
	// default (5); an explicit 0 hides the band.
	RecentTaskCount *int `json:"recent_task_count,omitempty"`
	// BubaoRetryLimit caps how many times 布宝 retries a task that failed
	// abnormally. Nil uses the default (2); an explicit 0 turns the automatic
	// retry off and leaves the failure to the user.
	BubaoRetryLimit *int `json:"bubao_retry_limit,omitempty"`
	// BubaoTitlePetAnimated gates the walking mascot on the 布宝 workbench
	// title bar. Nil means animated (backward compatible); an explicit false
	// keeps a single still portrait there.
	BubaoTitlePetAnimated *bool `json:"bubao_title_pet_animated,omitempty"`
	// BubaoModelPairing saves 布宝's assistant × task model pairing preset.
	// Zero value keeps the pre-pairing behavior. It only affects 布宝's own
	// calls and dispatched tasks, never the global default model.
	BubaoModelPairing BubaoModelPairingConfig `json:"bubao_model_pairing,omitempty"`
	// BubaoPatrolConfig is 布宝's scheduled patrol settings (P1-4). Off by
	// default: no schedule exists until the operator turns it on.
	BubaoPatrolConfig BubaoPatrolConfig `json:"bubao_patrol_config,omitempty"`
	// BubaoMaxConcurrentTasks caps how many 布宝-dispatched tasks execute at
	// once (P2-1). Unset/0 means the default (4); values are clamped 1..16.
	BubaoMaxConcurrentTasks int `json:"bubao_max_concurrent_tasks,omitempty"`
	// BubaoQueueRestoreOnRestart chooses the restart policy for queued,
	// not-yet-started tasks. Nil/false cancels them explicitly (the UI says
	// they are not kept); true restores them from the local queue file.
	BubaoQueueRestoreOnRestart *bool  `json:"bubao_queue_restore_on_restart,omitempty"`
	ShowAssistantEntry         bool   `json:"show_assistant_entry"`
	ShowHubRanking             *bool  `json:"show_hub_ranking,omitempty"`
	PetEnabled                 bool   `json:"pet_enabled,omitempty"`
	PetSkin                    string `json:"pet_skin,omitempty"`
	PetSize                    int    `json:"pet_size,omitempty"`
	PetMotionEnabled           *bool  `json:"pet_motion_enabled,omitempty"`
	PetMotionSound             *bool  `json:"pet_motion_sound_enabled,omitempty"`
	PetMotionSoundPreset       string `json:"pet_motion_sound_preset,omitempty"`
	PetTextInteraction         *bool  `json:"pet_text_interaction_enabled,omitempty"`
	PetVoiceInput              bool   `json:"pet_voice_input_enabled,omitempty"`
	PetVoiceReadback           bool   `json:"pet_voice_readback_enabled,omitempty"`
	PetFileDropEnabled         *bool  `json:"pet_file_drop_enabled,omitempty"`
	PetInteractionMode         string `json:"pet_interaction_mode,omitempty"`
	PetConversationMode        string `json:"pet_conversation_mode,omitempty"`
	PetReadbackMode            string `json:"pet_readback_mode,omitempty"`
	PetAutoRetryOnNoHear       bool   `json:"pet_auto_retry_on_no_hear,omitempty"`
	PetContinuousTimeout       int    `json:"pet_continuous_timeout_sec,omitempty"`
	PetQuietMode               bool   `json:"pet_quiet_mode,omitempty"`
	// PetVariant is retained for backward-compatible config decoding. Runtime always
	// uses the selected pack's default presentation.
	PetVariant string `json:"pet_variant,omitempty"`
	// PetVariantMigrated marks normalization of the retired quality-style setting.
	PetVariantMigrated bool `json:"pet_variant_migrated,omitempty"`
	// PetFigurativeUpgradePromptPending is retained only to clear old prompts.
	PetFigurativeUpgradePromptPending bool `json:"pet_figurative_upgrade_prompt_pending,omitempty"`
	// PetReducedMotion forces static frames and disables halo/SFX (explicit setting).
	PetReducedMotion bool `json:"pet_reduced_motion,omitempty"`
	// PetPositionLocked pins the desktop pet. In-place animation continues and
	// the user can still drag it. False, the zero value, roams freely.
	// The right-click menu writes it. A full settings save must not clear it.
	PetPositionLocked bool `json:"pet_position_locked,omitempty"`
	// PetAmbientCity is the city used by GUI background weather lookup for
	// hardware pets. Empty means auto-detect from the desktop's public network.
	PetAmbientCity         string `json:"pet_ambient_city,omitempty"`
	FloatingBtnX           int    `json:"floating_btn_x,omitempty"`
	FloatingBtnY           int    `json:"floating_btn_y,omitempty"`
	FloatingBtnPositionSet bool   `json:"floating_btn_position_set,omitempty"`
	LogDetailEnabled       bool   `json:"log_detail_enabled,omitempty"`
	// IM 闂?per-user QQ Bot (client-side gateway)
	QQBotEnabled   bool   `json:"qqbot_enabled,omitempty"`
	QQBotAppID     string `json:"qqbot_app_id,omitempty"`
	QQBotAppSecret string `json:"qqbot_app_secret,omitempty"`
	// QQBotOwnerOpenID is the fixed C2C user_openid for owner proactive push
	// (盯人 forward / scheduled self). When set, no prior private chat is required.
	QQBotOwnerOpenID string `json:"qqbot_owner_openid,omitempty"`
	// IM 闂?per-user Telegram Bot (client-side gateway)
	TelegramBotEnabled bool   `json:"telegram_bot_enabled,omitempty"`
	TelegramBotToken   string `json:"telegram_bot_token,omitempty"`
	// TelegramBotOwnerChatID is the fixed private chat id for owner proactive
	// push (盯人 / scheduled self). Stored as decimal string for JS-safe JSON.
	// When set, no prior bot message is required.
	TelegramBotOwnerChatID DecimalInt64String `json:"telegram_owner_chat_id,omitempty"`
	// Slack is an IM channel. Browser login stores the workspace bot token on
	// this computer. MBot IM settings copy that token into the cloud account
	// and then disconnect here, so one bot token keeps a single socket.
	// The model still sends through im_message with channel=slack.
	SlackEnabled      bool   `json:"slack_enabled,omitempty"`
	SlackClientID     string `json:"slack_client_id,omitempty"`
	SlackClientSecret string `json:"slack_client_secret,omitempty"`
	SlackBotToken     string `json:"slack_bot_token,omitempty"`
	SlackTeamID       string `json:"slack_team_id,omitempty"`
	SlackTeamName     string `json:"slack_team_name,omitempty"`
	SlackBotUserID    string `json:"slack_bot_user_id,omitempty"`
	// Facebook Messenger is a desktop webhook channel. Meta calls the local
	// listener (through a public HTTPS tunnel) and replies use the Graph Send API.
	MessengerEnabled         bool     `json:"messenger_enabled,omitempty"`
	MessengerPageID          string   `json:"messenger_page_id,omitempty"`
	MessengerPageAccessToken string   `json:"messenger_page_access_token,omitempty"`
	MessengerVerifyToken     string   `json:"messenger_verify_token,omitempty"`
	MessengerAppSecret       string   `json:"messenger_app_secret,omitempty"`
	MessengerGraphAPIVersion string   `json:"messenger_graph_api_version,omitempty"`
	MessengerWebhookPath     string   `json:"messenger_webhook_path,omitempty"`
	MessengerListenHost      string   `json:"messenger_listen_host,omitempty"`
	MessengerListenPort      int      `json:"messenger_listen_port,omitempty"`
	MessengerAllowFrom       []string `json:"messenger_allow_from,omitempty"`
	MessengerDMPolicy        string   `json:"messenger_dm_policy,omitempty"`
	MessengerDefaultPSID     string   `json:"messenger_default_psid,omitempty"`
	MessengerPublicBaseURL   string   `json:"messenger_public_base_url,omitempty"`
	// IM WeChat per-user (client-side gateway via iLink API)
	WeixinEnabled   bool   `json:"weixin_enabled,omitempty"`
	WeixinToken     string `json:"weixin_token,omitempty"`
	WeixinBaseURL   string `json:"weixin_base_url,omitempty"`
	WeixinCDNURL    string `json:"weixin_cdn_url,omitempty"`
	WeixinAccountID string `json:"weixin_account_id,omitempty"`
	WeixinLocalMode *bool  `json:"weixin_local_mode,omitempty"` // nil or true = local mode, false = remote/Hub mode
	// IM WeChat via Lansenger (client-side gateway)
	//
	// LansengerBots is the multi-bot configuration. Each enabled profile owns a
	// separate gateway and local agent runtime. The older singleton fields below
	// remain only as migration input for existing installations.
	LansengerBots         []LansengerBotProfile `json:"lansenger_bots,omitempty"`
	LansengerBotsMigrated bool                  `json:"lansenger_bots_migrated,omitempty"`
	LansengerEnabled      bool                  `json:"lansenger_enabled,omitempty"`
	LansengerAppID        string                `json:"lansenger_app_id,omitempty"`
	LansengerAppSecret    string                `json:"lansenger_app_secret,omitempty"`
	LansengerGatewayURL   string                `json:"lansenger_gateway_url,omitempty"` // API gateway base URL, default https://apigw.lx.qianxin.com
	LansengerWSSURL       string                `json:"lansenger_wss_url,omitempty"`     // optional WebSocket gateway override
	// LansengerIgnoredGroupIDs lists group IDs the bot should not respond to.
	// The bot remains in the group on the platform; only local handling is suppressed.
	LansengerIgnoredGroupIDs []string `json:"lansenger_ignored_group_ids,omitempty"`
	// Lansenger group-chat policy (aligned with OpenClaw 蓝信频道文档):
	// open | allowlist | disabled. Empty defaults to open.
	LansengerGroupPolicy string `json:"lansenger_group_policy,omitempty"`
	// LansengerAllowedGroupIDs is used when group policy is allowlist.
	LansengerAllowedGroupIDs []string `json:"lansenger_allowed_group_ids,omitempty"`
	// LansengerGroupFileMaxBytes limits persisted chat-history attachments per
	// group. Missing/zero values mean unlimited; negative values are normalized
	// to zero when read.
	LansengerGroupFileMaxBytes map[string]int64 `json:"lansenger_group_file_max_bytes,omitempty"`
	// LansengerRequireMention: when true (default), group messages must @ the bot.
	// Nil means default true. Set false to answer every group message.
	LansengerRequireMention *bool `json:"lansenger_require_mention,omitempty"`
	// LansengerRespondToAtAll: when require-mention is on, also treat @所有人 as a trigger.
	LansengerRespondToAtAll bool `json:"lansenger_respond_to_at_all,omitempty"`
	// LansengerAutoMentionReply: replies @ the original sender via platform reminder API.
	LansengerAutoMentionReply bool `json:"lansenger_auto_mention_reply,omitempty"`
	// LansengerAutoQuoteReply: replies attach refMsgId for a native platform quote.
	LansengerAutoQuoteReply bool `json:"lansenger_auto_quote_reply,omitempty"`
	// LansengerGroupKnowledgeSourceIDs restricts which local knowledge sources a
	// bot may read while answering a group message. An empty list means group
	// messages cannot access the knowledge base (safe default).
	LansengerGroupKnowledgeSourceIDs []string `json:"lansenger_group_knowledge_source_ids,omitempty"`
	// LansengerGroupAllowWebSearch enables web_search and web_fetch for local
	// Lansenger group turns. It is disabled by default because group messages are
	// untrusted public input; when enabled web_fetch may also download a file into
	// the agent working directory.
	LansengerGroupAllowWebSearch bool `json:"lansenger_group_allow_web_search,omitempty"`
	// LansengerGroupAllowAllDirectories removes the directory allowlist for group
	// messages. It is deliberately false by default: group bots otherwise have no
	// local filesystem access until an owner explicitly grants it.
	LansengerGroupAllowAllDirectories bool `json:"lansenger_group_allow_all_directories,omitempty"`
	// LansengerGroupAllowedDirectories is the local-directory allowlist used for
	// group-message file operations when AllowAllDirectories is false.
	LansengerGroupAllowedDirectories []string `json:"lansenger_group_allowed_directories,omitempty"`
	// IM 闂?local mode toggles for QQ Bot and Telegram (same semantics as WeChat)
	QQBotLocalMode     *bool `json:"qqbot_local_mode,omitempty"`     // nil = auto-detect, true = local, false = hub
	TelegramLocalMode  *bool `json:"telegram_local_mode,omitempty"`  // nil = auto-detect, true = local, false = hub
	LansengerLocalMode *bool `json:"lansenger_local_mode,omitempty"` // nil = auto-detect, true = local, false = hub
	// IM third-party local HTTP gateway.
	ThirdPartyGatewayEnabled   bool   `json:"thirdparty_gateway_enabled,omitempty"`
	ThirdPartyGatewayToken     string `json:"thirdparty_gateway_token,omitempty"`
	ThirdPartyGatewayHost      string `json:"thirdparty_gateway_host,omitempty"`
	ThirdPartyGatewayPort      int    `json:"thirdparty_gateway_port,omitempty"`
	ThirdPartyGatewayLocalMode *bool  `json:"thirdparty_gateway_local_mode,omitempty"`
	// Hardware settings delivered to paired third-party clients such as the
	// Macaron ESP32. The audio itself lives in the application data directory;
	// the config only keeps its stable local path.
	HardwareEnabled          bool   `json:"hardware_enabled,omitempty"`
	HardwareWelcomeEnabled   bool   `json:"hardware_welcome_enabled,omitempty"`
	HardwareWelcomeText      string `json:"hardware_welcome_text,omitempty"`
	HardwareWelcomeVoiceID   string `json:"hardware_welcome_voice_id,omitempty"`
	HardwareWelcomeAudioPath string `json:"hardware_welcome_audio_path,omitempty"`
	HardwareVolume           int    `json:"hardware_volume,omitempty"`
	HardwareBrightness       int    `json:"hardware_brightness,omitempty"`
	// HardwareDeviceAliases stores local-only display names keyed by hardware
	// client ID. These labels are never sent to the Hub or the ESP32.
	HardwareDeviceAliases map[string]string `json:"hardware_device_aliases,omitempty"`
	// HardwareAgentBindings stores the assistant policy selected for each paired
	// physical device. It is intentionally local to this GUI: Hub owns pairing
	// credentials, while the desktop owns the Agent instance that handles a turn.
	HardwareAgentBindings map[string]HardwareAgentBinding `json:"hardware_agent_bindings,omitempty"`
	// HardwareAllowCustomPets lets each Hub-bound hardware binding select its
	// own pet. It is deliberately opt-in: the default behavior is to mirror the
	// pet chosen in the desktop's system pet settings on every device.
	HardwareAllowCustomPets bool `json:"hardware_allow_custom_pets,omitempty"`
	// CodingQualityGateEnabled is a deprecated config field retained only for
	// backwards-compatible JSON decoding. The post-run coding quality audit has
	// been removed and IsCodingQualityGateEnabled always returns false.
	CodingQualityGateEnabled *bool `json:"coding_quality_gate_enabled,omitempty"`
	// CodingAdvisorEnabled turns on the review-slot advisor for coding turns.
	// Nil or true means on (product default since 2026-12); the advisor spends
	// the review slot on a second model call, so an operator who minds the
	// spend turns it off explicitly.
	CodingAdvisorEnabled *bool `json:"coding_advisor_enabled,omitempty"`
	// CodingFinalReviewEnabled turns on the host-triggered post-turn review on
	// the review slot. Nil or true means on (product default since 2026-12-27);
	// same-model pairs are skipped automatically so only an independent review
	// model spends tokens. A review is advisory only: it never blocks delivery
	// or grants permission.
	CodingFinalReviewEnabled *bool `json:"coding_final_review_enabled,omitempty"`
	// CodingPlanCoverageCheckEnabled turns on the pre-approval requirement
	// coverage check: the coding slot checks the review-written plan and lists
	// each requirement's step or gap. Nil or false means off (gray rollout).
	// A check that cannot run is recorded as coverage_unchecked and never blocks.
	CodingPlanCoverageCheckEnabled *bool `json:"coding_plan_coverage_check_enabled,omitempty"`
	// CodingFinalReviewTriggers lists which finished-work changes trigger a
	// post-turn final review when CodingFinalReviewEnabled is on. Comma-
	// separated ids from CodingFinalReviewValidTriggers; nil or empty means the
	// default set ("multi_file,bugfix,requirement_multi").
	CodingFinalReviewTriggers *string `json:"coding_final_review_triggers,omitempty"`
	// CodingFinalReviewMaxPerTurn caps how many post-turn final reviews one turn
	// may launch. Nil or <= 0 means 1; values above the limit are capped.
	CodingFinalReviewMaxPerTurn *int `json:"coding_final_review_max_per_turn,omitempty"`
	// ACP Mode B: GUI hosts industry ACP so VS Code programming agents use the
	// desktop AI assistant. Nil means default enabled. Port 0 = ephemeral bind.
	AcpHostEnabled *bool `json:"acp_host_enabled,omitempty"`
	AcpHostPort    int   `json:"acp_host_port,omitempty"` // preferred 18789; 0 = OS-assigned
	// AcpHostMirrorUI: when true (default), Mode B token/progress also emits
	// AI assistant Wails events so the GUI chat surface can mirror activity.
	AcpHostMirrorUI *bool `json:"acp_host_mirror_ui,omitempty"`
	// ACP client: MaClaw calls an external Agent Client Protocol agent as a
	// client. Nil AcpClientEnabled means off — the operator opts in by
	// pointing the GUI at an external ACP implementation.
	AcpClientEnabled *bool `json:"acp_client_enabled,omitempty"`
	// AcpAgentCommand is the executable of the external ACP agent (stdio
	// transport). Empty means no agent is configured.
	AcpAgentCommand string `json:"acp_agent_command,omitempty"`
	// AcpAgentArgs are extra arguments for the agent command.
	AcpAgentArgs string `json:"acp_agent_args,omitempty"`
	// AcpAgentTransport selects "stdio" (default, spawn the agent), "tcp"
	// (dial an already running ACP host) or "localrelay" (reach the local ACP
	// host on the person's computer through the local bridge).
	AcpAgentTransport string `json:"acp_agent_transport,omitempty"`
	// AcpAgentHost / AcpAgentPort address the ACP host for the tcp transport.
	AcpAgentHost string `json:"acp_agent_host,omitempty"`
	AcpAgentPort int    `json:"acp_agent_port,omitempty"`
	// AcpAgentToken authenticates the tcp transport (MaClaw Mode B token).
	AcpAgentToken string `json:"acp_agent_token,omitempty"`
	// AcpAgentAutoApprove answers the agent's permission requests with
	// allow_once. Workspace-scoped file access is already bounded by the
	// workspace root.
	AcpAgentAutoApprove *bool `json:"acp_agent_auto_approve,omitempty"`
	// AcpAgentEnv holds extra environment variables for the spawned external
	// ACP agent, as KEY=VALUE lines or as a JSON object. An agent that
	// authenticates from its own environment (the Antigravity ACP server
	// reads GEMINI_API_KEY) cannot be driven without it.
	AcpAgentEnv string `json:"acp_agent_env,omitempty"`
	// AcpAgentAuthMethod is the ACP authenticate method id used when the
	// agent needs a credential before it can create a session.
	AcpAgentAuthMethod string `json:"acp_agent_auth_method,omitempty"`
	// AcpAgentAuthToken is the credential for AcpAgentAuthMethod.
	AcpAgentAuthToken string `json:"acp_agent_auth_token,omitempty"`
	// AcpAgentAuthParams replaces the authenticate request params (JSON).
	// It exists for agents whose authenticate params carry a different
	// shape than the default one.
	AcpAgentAuthParams string `json:"acp_agent_auth_params,omitempty"`
	// MCP host: this GUI is an inbound MCP server so other tools can create
	// and read tasks. Nil or false means off. The listener starts only after
	// the user turns it on. Port 0 tries 18790, then an ephemeral port.
	// LanEnabled opts in to a wildcard bind so LAN clients can reach the same
	// endpoint; the API key stays mandatory for every caller.
	McpHostEnabled    *bool `json:"mcp_host_enabled,omitempty"`
	McpHostPort       int   `json:"mcp_host_port,omitempty"`
	McpHostLanEnabled *bool `json:"mcp_host_lan_enabled,omitempty"`
	// IMProgressNudgeEnabled controls whether IM channels show intermediate
	// progress/nudge messages. Nil means default true. When false, only the
	// first progress message and the final result are sent to the user.
	IMProgressNudgeEnabled *bool `json:"im_progress_nudge_enabled,omitempty"`
	// Extra tool configs for OEM brands (keyed by ExtraToolDef.ConfigKey)
	ExtraToolConfigs map[string]ToolConfig `json:"extra_tool_configs,omitempty"`
	// UI mode: "pro" (full coding tools) or "lite" (default, simplified, no coding tools)
	UIMode string `json:"ui_mode,omitempty"`
	// Skill purchase mode.
	SkillPurchaseMode string `json:"skill_purchase_mode,omitempty"` // "auto" (default) | "free_only"
	// Gossip auto publish setting.
	GossipAutoPublish bool `json:"gossip_auto_publish"`
	// TrayTaskCompletionNotify shows a tray balloon when a task finishes.
	// Nil means on, so configs saved before the switch keep the prompt.
	TrayTaskCompletionNotify *bool `json:"tray_task_completion_notify,omitempty"`
	// LLM trajectory logging.
	LLMTrajectoryLogging bool `json:"llm_trajectory_logging,omitempty"`
	// BugReportEnabled is a bounded diagnostic collection session. When enabled,
	// the desktop client remembers and forces trajectory/detail logging, then
	// restores the original values when the mode is disabled.
	//
	// Default on (2026-12-22): no omitempty so an explicit false persists across
	// restarts (a saved false is written, not omitted); a missing key keeps the
	// seeded true from AppConfigDefaults. The About panel's 故障报告 toggle reads
	// this field, so it renders on by default.
	BugReportEnabled            bool `json:"bug_report_enabled"`
	BugReportPreviousTrajectory bool `json:"bug_report_previous_trajectory,omitempty"`
	BugReportPreviousLogDetail  bool `json:"bug_report_previous_log_detail,omitempty"`
	// MemoryRecallLogEnabled enables detailed memory recall logging to a
	// dedicated file (~/.maclaw/logs/memory_recall.log). Records every recall
	// operation's query, scores, and returned entries for debugging/improving
	// the memory system. Default: false (disabled).
	MemoryRecallLogEnabled bool `json:"memory_recall_log_enabled,omitempty"`
	// MemoryDiagnosticsEnabled enables startup memory diagnostics collection
	// (writes heap.pprof, goroutine.pprof, and detailed runtime/WebView2 memory
	// snapshots under ~/.maclaw/logs/). Default: false (disabled).
	MemoryDiagnosticsEnabled bool `json:"memory_diagnostics_enabled,omitempty"`
	// KnowledgeAutoRecallEnabled is retained for config compatibility.
	// Hosts no longer inject warehouse bodies into the system prompt; retrieval
	// is on-demand via knowledge_search / memory tools. Nil means default true.
	KnowledgeAutoRecallEnabled *bool `json:"knowledge_auto_recall_enabled,omitempty"`
	// KnowledgeAutoRecallMinScore overrides the minimum FTS score required for
	// auto-recall injection. Zero means use the shared default (0.3).
	KnowledgeAutoRecallMinScore float64 `json:"knowledge_auto_recall_min_score,omitempty"`
	// Trial-and-Reflect setting.
	TrialReflectEnabled bool `json:"trial_reflect_enabled,omitempty"`
	// LocalNeedleEnabled enables the local Needle micro-router. Default false:
	// MacLaw keeps using the existing LLM/rule paths unless explicitly enabled.
	LocalNeedleEnabled bool `json:"local_needle_enabled,omitempty"`
	// LocalNeedleLogEnabled records local, redacted micro-decision events for
	// later Needle fine-tuning. Default false and local-only.
	LocalNeedleLogEnabled bool `json:"local_needle_log_enabled,omitempty"`
	// LocalNeedleTrainingExportEnabled allows exporting collected local Needle
	// events into supervised training datasets. Default false.
	LocalNeedleTrainingExportEnabled bool `json:"local_needle_training_export_enabled,omitempty"`
	// LocalNeedleModelPath points to a local Needle model artifact. Empty means
	// use the packaged/default location when the feature is enabled.
	LocalNeedleModelPath string `json:"local_needle_model_path,omitempty"`
	// LocalNeedleMinConfidence is the minimum confidence required before a local
	// Needle decision can replace the LLM classifier. Zero uses the runtime default.
	LocalNeedleMinConfidence float64 `json:"local_needle_min_confidence,omitempty"`
	// LLM token usage statistics.
	LLMTokenUsage map[string]*TokenUsageStat `json:"llm_token_usage,omitempty"`
	// LLMProfileTokenUsage is the profile-aware successor to LLMTokenUsage.
	// Keys are opaque stable composites of execution profile, provider ID and
	// final request model. LLMTokenUsage remains untouched as a read-only
	// legacy/provider aggregate for older clients and historical data.
	LLMProfileTokenUsage map[string]*TokenUsageStat `json:"llm_profile_token_usage,omitempty"`
	// LLMTokenUsageByDay keeps calendar-day counters so the sidebar can show
	// today, this week, and this month. The outer key is a local YYYY-MM-DD.
	// Inner keys match LLMTokenUsage, or LLMProfileTokenUsage when prefixed
	// with "profile:". Rows older than the retention window are dropped.
	LLMTokenUsageByDay map[string]map[string]*TokenUsageStat `json:"llm_token_usage_by_day,omitempty"`
	// LLMTaskTokenUsage accumulates provider-reported token totals per task
	// (keyed by normalized projectPath). It is intentionally independent of
	// ResetLLMTokenUsage so a task's properties dialog keeps its lifetime total.
	LLMTaskTokenUsage map[string]*TokenUsageStat `json:"llm_task_token_usage,omitempty"`
	// Onboarding completion flag. Must NOT use omitempty — a false value must
	// be explicitly serialized so that full-config SaveConfig writes do not
	// accidentally drop the field, causing the wizard to reappear on restart.
	OnboardingDone bool `json:"onboarding_done"`
	// Embedding / vector search toggle.
	VectorSearchEnabled bool `json:"vector_search_enabled"`
	// OfficeRead controls the staged replacement of the native Office text
	// extractors. It is intentionally independent from GUI settings so the
	// same persisted policy is available to every document entry point.
	// Environment variables remain the highest-priority operational override.
	OfficeReadEngine  string   `json:"office_read_engine,omitempty"`
	OfficeReadFormats []string `json:"office_read_formats,omitempty"`
	// OfficeReadScopeMigrated records the one-time promotion from the historic
	// default `.ppt`-only scope to the current six-format default. It keeps a
	// user-selected narrow allowlist made after that promotion eligible for the
	// normal format-level rollback contract.
	// No omitempty: false means a legacy `.ppt`-only policy still needs its
	// one-time promotion, and that state must survive a read/write cycle.
	OfficeReadScopeMigrated bool  `json:"office_read_scope_migrated"`
	OfficeReadFallback      *bool `json:"office_read_fallback,omitempty"`
	// OfficeReadEmitMarkdown enables controlled structured Markdown/image
	// consumption by the knowledge-base importer. Chat extraction remains
	// text-only regardless of this setting.
	OfficeReadEmitMarkdown *bool `json:"office_read_emit_markdown,omitempty"`
	// ASR toggle.
	ASREnabled bool `json:"asr_enabled"`
	// OCR toggle — gates the ocr_recognize tool, the background model
	// preload/download, and local OCR of chat image attachments for non-vision
	// models. It does NOT gate computer use / GUI automation / browser tasks:
	// those use the shared native PP-OCRv6 provider (no Python sidecar
	// required) whenever the model files are installed.
	OCREnabled bool `json:"ocr_enabled"`
	// OCRModelTier selects the PP-OCRv6 model size: "tiny", "small" or
	// "medium". Empty means the default tier (see NormalizeOCRModelTier).
	OCRModelTier string `json:"ocr_model_tier,omitempty"`
	// FormulaEnabled gates FormulaNet inside ocr_recognize (mode=formula)
	// and the background download shown in the OCR section of AI model
	// settings. Text OCR stays on OCREnabled. Absent values stay enabled.
	FormulaEnabled bool `json:"formula_enabled"`
	// LatexTinyTeXEnabled installs the official TinyTeX-0 bootstrap and then
	// TeX Live scheme-small in the background. Absent values stay enabled.
	LatexTinyTeXEnabled bool `json:"latex_tinytex_enabled"`
	// Diarization toggle. When enabled, the CAM++ speaker embedding model is
	// downloaded in the background and made available for meeting transcription.
	DiarizationEnabled bool `json:"diarization_enabled"`
	// ASR voice correction: after local ASR, run a light LLM pass to fix
	// obvious homophone/typo errors and (in continuous mode) drop non-commands.
	// Default true via AppConfigDefaults; set false to send raw ASR text.
	ASRVoiceCorrectionEnabled bool `json:"asr_voice_correction_enabled"`
	// Calibrated noise floor for voice input VAD.
	// 0 = not calibrated (use auto-calibration). Positive value = calibrated RMS baseline.
	// Set by the "Calibrate Microphone" button in settings.
	NoiseFloorCalibrated float64 `json:"noise_floor_calibrated,omitempty"`
	// Calibrated speech energy level for voice input VAD.
	// 0 = not calibrated (use multiplier-based threshold). Positive value = average speech RMS.
	// Set by the second phase of microphone calibration (user reads a sentence aloud).
	SpeechLevelCalibrated float64 `json:"speech_level_calibrated,omitempty"`
	// TTS toggle — enables voice readback of AI responses.
	TTSEnabled bool `json:"tts_enabled"`
	// TTSVoiceID stores the selected Kokoro voice id. Empty means default.
	TTSVoiceID string `json:"tts_voice_id,omitempty"`
	// TTS auto voice summary — when enabled, IM channel responses automatically
	// include a voice summary version (语音摘要). Only affects IM channels
	// (飞书/企微/QQ/钉钉), not the desktop panel.
	TTSAutoVoiceSummary bool `json:"tts_auto_voice_summary,omitempty"`
	// BotVoiceReadback reads a settled desktop-bot reply aloud on this
	// computer when TTS is enabled. Toggled in the bot settings voice tab.
	BotVoiceReadback bool `json:"bot_voice_readback_enabled,omitempty"`
	// BotBusyMotionAlways keeps the busy bot avatars blinking even when the OS
	// asks for reduced motion. Absent means follow the system preference.
	// Toggled in the bot settings motion tab.
	BotBusyMotionAlways bool `json:"bot_busy_motion_always,omitempty"`
	// BotNotifySoundEnabled plays an alert sound when an MBot needs the person
	// to take over (a question, a confirmation, a desktop handover). Nil means
	// on. An explicit false keeps the tray message but stays silent.
	// Toggled in the bot settings notification tab.
	BotNotifySoundEnabled *bool `json:"bot_notify_sound_enabled,omitempty"`
	// BotNotifySoundPreset picks the alert tone: "chime", "ding", "bell",
	// "alarm", or "soft". An empty value means "chime".
	BotNotifySoundPreset string `json:"bot_notify_sound_preset,omitempty"`
	// AgentVoiceReadback speaks a short summary of each settled Agent reply
	// on this computer through the local Kokoro model. One switch for every
	// Agent surface. Absent means off.
	AgentVoiceReadback bool `json:"agent_voice_readback_enabled,omitempty"`
	// Audio device selection — stores the deviceId from navigator.mediaDevices.
	// Empty string = system default device.
	AudioInputDeviceID  string `json:"audio_input_device_id,omitempty"`
	AudioOutputDeviceID string `json:"audio_output_device_id,omitempty"`
	// Screen parsing (YOLO) toggle 鈥?enables vision-based UI element detection.
	// Default: enabled (nil = true). Uses *bool so we can distinguish "not set" from "false".
	ScreenParsingEnabled *bool `json:"screen_parsing_enabled,omitempty"`
	// UI zoom factor (0.5 ~ 2.0 manual). 0 / omit = Auto (DPI-adaptive on the frontend).
	UIZoomFactor float64 `json:"ui_zoom_factor,omitempty"`
	// Chat font size in pixels (12 ~ 24, 0 = default 14).
	ChatFontSize int `json:"chat_font_size,omitempty"`
	// Conversation-assistant font id. Empty or "system" keeps the current UI face.
	// Ids are the conversation catalog in guiapp/frontend/src/components/ai/assistantFonts.ts.
	ChatFontFamily string `json:"chat_font_family,omitempty"`
	// Programming-assistant font id. Empty or "system" keeps the current UI face.
	// Ids are the coding catalog in assistantFonts.ts. Independent from ChatFontFamily.
	CodingFontFamily string `json:"coding_font_family,omitempty"`
	// ChatBubblesEnabled draws the frame around messages in the assistant
	// conversation. Nil means on. An explicit false hides that frame and
	// leaves the message text.
	ChatBubblesEnabled *bool `json:"chat_bubbles_enabled,omitempty"`
	// BootIntroSoundEnabled plays the startup brand clip with its sound.
	// Nil means on. An explicit false starts every pass muted; the viewer can
	// still unmute by clicking the clip. The static pre-React splash reads the
	// localStorage mirror (bootIntroSoundSetting.ts), not this field.
	BootIntroSoundEnabled *bool `json:"boot_intro_sound_enabled,omitempty"`
	// UserProfileMode persists the user's choice for the profile system mode:
	// "on", "shadow", or "off" (empty defaults to "shadow"). An explicit
	// MACLAW_PROFILE environment variable takes precedence.
	UserProfileMode string `json:"user_profile_mode,omitempty"`
	// PreviewAutoOpen pops the assistant preview pane when a task creates or
	// modifies a file. Nil means on. An explicit false keeps automatic diff
	// preview closed; the user can still open it manually and those files
	// appear as tabs. A web page or an image still opens. A later diff does
	// not replace that page or image, and an open pane does not jump to
	// another source file. The desktop applies that exemption; this field is
	// only the switch.
	PreviewAutoOpen *bool `json:"preview_auto_open,omitempty"`
	// SSH host presets.
	SSHHosts []SSHHostEntry `json:"ssh_hosts,omitempty"`
	// Knowledge Skill token budget.
	KnowledgeSkillTokenBudget int `json:"knowledge_skill_token_budget"`
	// KnowledgeVisionLLM — optional Vision LLM for high-quality image descriptions
	// in the knowledge base. When configured and verified, used instead of OCR for
	// generating image descriptions during import.
	KnowledgeVisionLLM KnowledgeVisionLLMConfig `json:"knowledge_vision_llm,omitempty"`
	// KnowledgeIncludeImages — when true, directory imports include image files
	// (.png/.jpg/.jpeg/.gif/.webp/.bmp). Default false to avoid importing
	// decorative images that pollute the knowledge base.
	KnowledgeIncludeImages bool `json:"knowledge_include_images,omitempty"`
	// AuxiliaryLLM — lightweight LLM for background tasks (compression,
	// skill repair, session search summarization). When configured, used
	// in preference to the main LLM to reduce cost and latency.
	AuxiliaryLLM AuxiliaryLLMConfig `json:"auxiliary_llm,omitempty"`
	// ModelRoutes — per-task-type model overrides. Keys are task types
	// (intent/fast/reasoning/vision/summary/default), values override
	// the primary LLM config for that task type. When a task type has no
	// route, falls back to AuxiliaryLLM (for lightweight tasks) or primary.
	// Example: {"intent": {"model": "glm-4-flash"}, "reasoning": {"model": "deepseek-coder"}}
	ModelRoutes map[string]ModelRouteConfig `json:"model_routes,omitempty"`
	// CodingRoutePref is the default pure-coding workbench model preference
	// (auto|primary|reasoning|vision). Seeded into sticky memory when a session
	// has not set an explicit preference yet.
	CodingRoutePref string `json:"coding_route_pref,omitempty"`
	// CodingCheckpointSidecarMaxMB is the soft global cap for pure-coding
	// checkpoint sidecar files (disk). 0 = default 256 MiB. Min effective 32.
	CodingCheckpointSidecarMaxMB int `json:"coding_checkpoint_sidecar_max_mb,omitempty"`
	// CodingRoutePrefMirror, when true, writing a session route pref also
	// updates CodingRoutePref so new sessions inherit the last choice.
	// Default false (only explicit settings write the default).
	CodingRoutePrefMirror bool `json:"coding_route_pref_mirror,omitempty"`
	// MoA — Mixture of Agents (multi-model council) presets. See docs/moa-mixture-of-agents-design-zh.md.
	MoA MoAConfig `json:"moa,omitempty"`
	// SharedAgentLoopEnabled routes eligible chat/background turns through
	// corelib/agent.RunLoop. Can also be forced via env MACLAW_SHARED_AGENT_LOOP.
	// Workflow doc phases stay on the legacy IM loop unless the workflow pilot
	// env is set. New installs default this true via AppConfigDefaults.
	// No omitempty: default is true and UnmarshalJSON seeds AppConfigDefaults,
	// so false must be written explicitly to survive reload.
	SharedAgentLoopEnabled bool `json:"shared_agent_loop_enabled"`
	// SharedAgentLoopMigrated is set after the one-time upgrade that enables
	// SharedAgentLoopEnabled for existing installs. Once true, the migrator
	// will not re-enable the flag if the user later turns it off.
	// No omitempty for the same default-true reason.
	SharedAgentLoopMigrated bool `json:"shared_agent_loop_migrated"`
	// SkillEvolutionDefaultMigrated is set after the one-time upgrade that
	// turns skill evolution on for installs that predate the default-on flip.
	// Those installs carry a machine-seeded explicit false (the old default was
	// persisted on every save), which is indistinguishable from a real opt-out;
	// the migration flips it once. Once true the migrator never re-enables the
	// switch if the user later turns it off. It is deliberately NOT seeded in
	// AppConfigDefaults: UnmarshalJSON applies defaults to absent keys, and a
	// true seed would mark every legacy install as already migrated.
	// No omitempty for the same default-true reason.
	SkillEvolutionDefaultMigrated bool `json:"skill_evolution_default_migrated"`
	// VectorSearchDefaultMigrated is set after the one-time repair that turns
	// vector search back on for installs whose stored false came from a seed
	// or bulk zero-value write rather than an explicit toggle (see
	// configdb.KeySetAfterSeed). Deliberately NOT seeded in AppConfigDefaults:
	// an absent key must run the migration once, and once true a later opt-out
	// is preserved.
	VectorSearchDefaultMigrated bool `json:"vector_search_default_migrated"`
	// VisionProbeImagesMigrated is set after the one-time reset of negative
	// vision-probe verdicts recorded before request building stopped dropping
	// media blocks. A probe whose image the client stripped could only answer
	// "no image" / reject, so those negatives are not capability evidence.
	// Positive verdicts are kept; dropped negative models become unknown and
	// are re-probed through the normal image probe. Deliberately NOT seeded in
	// AppConfigDefaults: an absent key runs the migration once.
	// No omitempty for the same default-true reason.
	VisionProbeImagesMigrated bool `json:"vision_probe_images_migrated"`
	// SharedAgentLoopCanaryPercent is optional sticky canary 0..100 for the
	// shared agent loop. nil = use env MACLAW_SHARED_AGENT_LOOP_PERCENT or 100.
	// Env always wins when set. 0 explicitly means 0% (never divert by canary).
	SharedAgentLoopCanaryPercent *int `json:"shared_agent_loop_canary_percent,omitempty"`
	// SharedAgentLoopWorkflow enables non-doc WorkflowAgentLoop on the shared
	// path (doc phases stay legacy). Env MACLAW_SHARED_AGENT_LOOP_WORKFLOW
	// overrides when set (on/off).
	SharedAgentLoopWorkflow bool `json:"shared_agent_loop_workflow,omitempty"`
	// SemanticCodingCanaryPercent is the rollback dial for the managed semantic
	// coding family, sticky 0..100. nil = env MACLAW_SEMANTIC_CODING_PERCENT or
	// 100. It is separate from SharedAgentLoopCanaryPercent because managed
	// coding turns bypass the shared-loop strangler, so that dial cannot
	// withdraw them. 0 returns coding turns to pre-migration refusal.
	SemanticCodingCanaryPercent *int `json:"semantic_coding_canary_percent,omitempty"`
	// DailyLLMBudgetUSD — daily LLM API cost budget in USD. When exceeded,
	// the agent warns the user and may throttle non-essential LLM calls.
	// 0 means unlimited (default).
	DailyLLMBudgetUSD float64 `json:"daily_llm_budget_usd,omitempty"`
	// AutoFetch — periodic data fetching from external sources.
	AutoFetchEnabled     bool     `json:"auto_fetch_enabled,omitempty"`
	AutoFetchIntervalMin int      `json:"auto_fetch_interval_min,omitempty"` // default 20
	AutoFetchRSSFeeds    []string `json:"auto_fetch_rss_feeds,omitempty"`
	AutoFetchWatchDirs   []string `json:"auto_fetch_watch_dirs,omitempty"`
	// NudgeDisabled — when true, the post-use skill nudge system is
	// completely disabled. No nudge messages will be injected into the
	// conversation after complex tasks, skill failures, or user corrections.
	NudgeDisabled bool `json:"nudge_disabled,omitempty"`
	// WorkingDirectory is the user-configured default working directory for
	// agent tasks (bash, craft_tool, confirmation panel, etc.). When empty,
	// falls back to ~/.maclaw/workspace via corelib.WorkspaceDir().
	WorkingDirectory string `json:"working_directory,omitempty"`
	// DataDir is the user-configured data directory for all maclaw persistent
	// data (memories, logs, skills, conversations, etc.). When empty, defaults
	// to ~/.maclaw. config.db always stays at ~/.maclaw/config.db regardless
	// of this setting. Changes take effect after restart.
	DataDir string `json:"data_dir,omitempty"`
	// Coding knowledge base settings (experience accumulation by CodingSubAgent)
	CodingKnowledgeAutoSaveMode  string `json:"coding_knowledge_auto_save_mode,omitempty"`  // observe/auto/off
	CodingKnowledgeSaveStrategy  string `json:"coding_knowledge_save_strategy,omitempty"`   // always/on_success/on_retry_success/off
	CodingKnowledgeMaxPerProject int    `json:"coding_knowledge_max_per_project,omitempty"` // single project limit, default 200
	CodingKnowledgeMaxTotal      int    `json:"coding_knowledge_max_total,omitempty"`       // global limit, default 1000
	// Reviewed project experiences are prompt-injectable after confirmation. Keep
	// their count and aggregate local token estimate bounded independently from
	// the broader candidate cache.
	CodingKnowledgeMaxReviewedPerProject       int `json:"coding_knowledge_max_reviewed_per_project,omitempty"`        // default 100
	CodingKnowledgeMaxReviewedTokensPerProject int `json:"coding_knowledge_max_reviewed_tokens_per_project,omitempty"` // default 30000
	// AutoPromoteObservations is the number of independent runtime tasks that
	// must produce the same guidance before an auto-mode candidate becomes
	// active. Zero uses the built-in default (2); values below 2 are clamped.
	CodingKnowledgeAutoPromoteObservations int `json:"coding_knowledge_auto_promote_observations,omitempty"`

	// FavoriteEmployees stores the IDs of up to 9 user-configured pinned digital
	// employees shown as quick-access buttons in the sidebar nav rail. Order matters.
	// One additional slot is always reserved for the resident employee (total 10 slots).
	FavoriteEmployees []string `json:"favorite_employees,omitempty"`
	// FavoriteEmployeeNames stores user-defined display names for pinned digital employees.
	FavoriteEmployeeNames map[string]string `json:"favorite_employee_names,omitempty"`
	// ShowCodingToolEntry controls whether the coding tool selector (Claude Code,
	// Optional coding tools can be hidden in the sidebar. Default: false (hidden).
	ShowCodingToolEntry bool `json:"show_coding_tool_entry,omitempty"`
	// VEAllowedDirectories is the list of local filesystem directories
	// that the VE is authorized to access for file operations (list, read, send).
	// Machine-specific, not synced to Hub.
	VEAllowedDirectories []string `json:"ve_allowed_directories,omitempty"`
	// VEApprovalConfigJSON stores the VE approval capability configuration as raw JSON.
	// Parsed by the gui package into VEApprovalConfig struct.
	VEApprovalConfigJSON string `json:"ve_approval_config,omitempty"`
}

// HardwareAgentBinding is the per-device assistant policy for a paired
// hardware client. Empty mode selects the normal assistant; an empty voice
// resolves to the hardware reply default (Xiaoxiao).
type HardwareAgentBinding struct {
	AssistantMode string `json:"assistant_mode,omitempty"` // general | expert
	ExpertID      string `json:"expert_id,omitempty"`
	TTSVoiceID    string `json:"tts_voice_id,omitempty"`
}

// DefaultHardwareTTSVoiceID is the reply voice used for newly paired hardware
// when the user has not selected another voice.
const DefaultHardwareTTSVoiceID = "zf_xiaoxiao"

// EffectiveAssistantMode returns a safe, stable mode for old or incomplete
// configurations. Devices start as a normal assistant unless explicitly bound
// to an expert.
func (b HardwareAgentBinding) EffectiveAssistantMode() string {
	if strings.EqualFold(strings.TrimSpace(b.AssistantMode), LansengerAssistantModeExpert) {
		return LansengerAssistantModeExpert
	}
	return LansengerAssistantModeGeneral
}

// Normalized returns the persisted representation used by local device policy
// reads and writes.
func (b HardwareAgentBinding) Normalized() HardwareAgentBinding {
	b.AssistantMode = b.EffectiveAssistantMode()
	b.ExpertID = strings.TrimSpace(b.ExpertID)
	b.TTSVoiceID = strings.TrimSpace(b.TTSVoiceID)
	if b.TTSVoiceID == "" {
		b.TTSVoiceID = DefaultHardwareTTSVoiceID
	}
	if b.AssistantMode != LansengerAssistantModeExpert {
		b.ExpertID = ""
	}
	return b
}

// LansengerAssistantMode selects the persona bound to a Lansenger bot.
const (
	LansengerAssistantModeGeneral = "general"
	LansengerAssistantModeExpert  = "expert"
)

// LansengerBotProfile is a self-contained Lansenger bot binding. Secrets are
// persisted with the normal application configuration; UI-facing APIs must
// return a redacted DTO rather than this value directly.
//
// A profile is deliberately self-contained for all group policies. This keeps
// one bot's permissions from changing another bot merely because both happen
// to run in the same desktop process.
type LansengerBotProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	AppID      string `json:"app_id"`
	AppSecret  string `json:"app_secret"`
	GatewayURL string `json:"gateway_url,omitempty"`
	WSSURL     string `json:"wss_url,omitempty"`

	AssistantMode       string   `json:"assistant_mode,omitempty"`
	ExpertID            string   `json:"expert_id,omitempty"`
	InitialPrompt       string   `json:"initial_prompt,omitempty"`
	WorkingDirectory    string   `json:"working_directory,omitempty"`
	DocumentDirectories []string `json:"document_directories,omitempty"`
	KnowledgeSourceIDs  []string `json:"knowledge_source_ids,omitempty"`

	GroupPolicy         string           `json:"group_policy,omitempty"`
	AllowedGroupIDs     []string         `json:"allowed_group_ids,omitempty"`
	IgnoredGroupIDs     []string         `json:"ignored_group_ids,omitempty"`
	GroupFileMaxBytes   map[string]int64 `json:"group_file_max_bytes,omitempty"`
	RequireMention      *bool            `json:"require_mention,omitempty"`
	RespondToAtAll      bool             `json:"respond_to_at_all,omitempty"`
	AutoMentionReply    *bool            `json:"auto_mention_reply,omitempty"`
	AutoQuoteReply      bool             `json:"auto_quote_reply,omitempty"`
	AllowWebSearch      bool             `json:"allow_web_search,omitempty"`
	AllowAllDirectories bool             `json:"allow_all_directories,omitempty"`
	AllowedDirectories  []string         `json:"allowed_directories,omitempty"`
	// AnswerCache belongs to this bot profile rather than the application-wide
	// reply-cache setting. A nil value is a profile created before this setting
	// existed and resolves to the safe UI default: enabled with a zero-day TTL.
	// The pointer preserves an explicit disabled zero-day policy on newer bots.
	AnswerCache *AnswerCacheConfig `json:"answer_cache,omitempty"`
}

// DefaultLansengerBotProfileID is the stable identity assigned when a legacy
// single-bot installation is upgraded. It is intentionally not derived from
// AppID: credentials can be rotated without changing a bot's history scope.
const DefaultLansengerBotProfileID = "lansenger-default"

// EffectiveAssistantMode returns a valid mode. General assistant is the safe
// default so creating a bot never requires creating an expert first.
func (p LansengerBotProfile) EffectiveAssistantMode() string {
	if strings.EqualFold(strings.TrimSpace(p.AssistantMode), LansengerAssistantModeExpert) {
		return LansengerAssistantModeExpert
	}
	return LansengerAssistantModeGeneral
}

// IsConfigured reports whether this profile can make a Lansenger connection.
func (p LansengerBotProfile) IsConfigured() bool {
	return p.Enabled && strings.TrimSpace(p.ID) != "" && strings.TrimSpace(p.AppID) != "" && strings.TrimSpace(p.AppSecret) != ""
}

// EffectiveAutoMentionReply keeps new bot profiles safe and conversational in
// group chats. Nil represents the product default (mention the asker); false
// is an explicit administrator opt-out.
func (p LansengerBotProfile) EffectiveAutoMentionReply() bool {
	return p.AutoMentionReply == nil || *p.AutoMentionReply
}

// EffectiveAnswerCache returns this bot instance's reply-cache policy. Its
// zero TTL remains the safe default: no completed answer is reused.
func (p LansengerBotProfile) EffectiveAnswerCache() AnswerCacheConfig {
	if p.AnswerCache == nil {
		return DefaultAnswerCacheConfig()
	}
	return p.AnswerCache.WithDefaults()
}

// ApplyLansengerMultiBotMigration copies a legacy Lansenger configuration into
// one independently-addressable bot profile. It is idempotent and deliberately
// preserves legacy boolean values, including an explicit false for @ replies.
// Callers own persistence so they can include it in their normal atomic config
// write protocol.
func ApplyLansengerMultiBotMigration(cfg *AppConfig) bool {
	if cfg == nil || cfg.LansengerBotsMigrated {
		return false
	}
	cfg.LansengerBotsMigrated = true
	if len(cfg.LansengerBots) != 0 || !cfg.LansengerEnabled || strings.TrimSpace(cfg.LansengerAppID) == "" || strings.TrimSpace(cfg.LansengerAppSecret) == "" {
		return true
	}
	autoMention := cfg.LansengerAutoMentionReply
	cfg.LansengerBots = []LansengerBotProfile{{
		ID:                  DefaultLansengerBotProfileID,
		Name:                "默认蓝信机器人",
		Enabled:             true,
		AppID:               cfg.LansengerAppID,
		AppSecret:           cfg.LansengerAppSecret,
		GatewayURL:          cfg.LansengerGatewayURL,
		WSSURL:              cfg.LansengerWSSURL,
		AssistantMode:       LansengerAssistantModeGeneral,
		GroupPolicy:         cfg.LansengerGroupPolicy,
		AllowedGroupIDs:     append([]string(nil), cfg.LansengerAllowedGroupIDs...),
		IgnoredGroupIDs:     append([]string(nil), cfg.LansengerIgnoredGroupIDs...),
		GroupFileMaxBytes:   cloneLansengerGroupFileLimits(cfg.LansengerGroupFileMaxBytes),
		RequireMention:      cfg.LansengerRequireMention,
		RespondToAtAll:      cfg.LansengerRespondToAtAll,
		AutoMentionReply:    &autoMention,
		AutoQuoteReply:      cfg.LansengerAutoQuoteReply,
		KnowledgeSourceIDs:  append([]string(nil), cfg.LansengerGroupKnowledgeSourceIDs...),
		AllowWebSearch:      cfg.LansengerGroupAllowWebSearch,
		AllowAllDirectories: cfg.LansengerGroupAllowAllDirectories,
		AllowedDirectories:  append([]string(nil), cfg.LansengerGroupAllowedDirectories...),
		AnswerCache:         answerCacheConfigPtr(cfg.AnswerCache.WithDefaults()),
	}}
	return true
}

func answerCacheConfigPtr(value AnswerCacheConfig) *AnswerCacheConfig {
	return &value
}

func cloneLansengerGroupFileLimits(in map[string]int64) map[string]int64 {
	if in == nil {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// MaclawLLMProfile chooses a configured provider and model for one execution
// profile. ProviderID deliberately refers to the provider's stable ID rather
// than its editable display name, and never contains credentials.
type MaclawLLMProfile struct {
	ProviderID       string `json:"provider_id,omitempty"`
	Model            string `json:"model,omitempty"`
	InheritAssistant bool   `json:"inherit_assistant,omitempty"`
}

// CloudAgentModelPin is ONE cloud instance's per-instance model choice,
// written when the operator switches models from the cloud task page. It is
// a desktop-side record only: the hub keeps just the display label/model of
// the outer set and never the coding split, so this pin is what the switcher
// reads back and what re-pushes build the missing slot from. A pinned
// instance also stops the 云端 Agent default fan-out
// (applyCloudAgentLLMDefaultAfterProfilesChange) from overwriting it — an
// explicit choice must survive unrelated assignment saves.
//
// The outer ProviderID/Model pair is the review slot on a coding instance
// (the main turn) and the only slot on a session instance. The Coding* pair
// is the implement (编码) slot and is empty on session instances. Official
// marks a deliberate return to the Hub official model; the zero value (no
// pin at all) means the instance still follows the global 云端 Agent default.
type CloudAgentModelPin struct {
	Official           bool   `json:"official,omitempty"`
	ProviderID         string `json:"provider_id,omitempty"`
	ProviderName       string `json:"provider_name,omitempty"`
	Model              string `json:"model,omitempty"`
	CodingProviderID   string `json:"coding_provider_id,omitempty"`
	CodingProviderName string `json:"coding_provider_name,omitempty"`
	CodingModel        string `json:"coding_model,omitempty"`
	UpdatedAt          int64  `json:"updated_at,omitempty"`
}

// MaclawLLMRoleAssignment is one desktop loop's model.
// InheritHub nil or true follows the Hub role snapshot. False is a local pin
// and requires Model. A *bool is required because false must survive JSON.
// ProviderID optionally selects which provider the pinned model runs on;
// empty keeps the legacy behaviour (the Hub provider when one exists,
// otherwise the assistant provider).
type MaclawLLMRoleAssignment struct {
	Model      string `json:"model,omitempty"`
	InheritHub *bool  `json:"inherit_hub,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
}

// InheritsHub reports the default: missing or true follows Hub.
func (a MaclawLLMRoleAssignment) InheritsHub() bool {
	return a.InheritHub == nil || *a.InheritHub
}

// MaclawLLMHubRoleModels is the desktop copy of Hub ServiceStatus.role_models.
type MaclawLLMHubRoleModels struct {
	Foreground  string `json:"foreground,omitempty"`
	Background  string `json:"background,omitempty"`
	ComputerUse string `json:"computer_use,omitempty"`
}

// MaclawHubBotRole modes written by Hub Bot management.
const (
	MaclawHubBotRoleInherit = "inherit"
	MaclawHubBotRolePin     = "pin"
	MaclawHubBotRoleUnused  = "unused"
	// MaclawGoLLMModeDefault means the service (Hub route or an administrator
	// role assignment) chooses every bot role.
	MaclawGoLLMModeDefault = "default"
	// MaclawGoLLMModeCustom means the owner's per-role pins are the only
	// source for bot role models. A role left unset still follows the service.
	MaclawGoLLMModeCustom = "custom"
)

// DesktopBotLLMAccount is one Hub user's cached bot-model view on the desktop.
// ChoiceJSON is the view without credentials.
type DesktopBotLLMAccount struct {
	Migrated   bool   `json:"migrated,omitempty"`
	ChoiceJSON string `json:"choice_json,omitempty"`
	// Pending are local role pins that still need a save before Hub has them.
	// They must not be cleared just because another role was stored.
	Pending []string `json:"pending,omitempty"`
}

// MaclawHubBotRole is one Bot-management role assignment. Mode inherit (or
// empty) follows the default current provider. Pin requires Provider, which
// is a provider display name (or hub-llm for the official group). Unused is
// grounder-only: no grounding model. Model, when set on a pin, overrides the
// provider's default model for this role; the official group ignores it
// because the hub service schedules its own model.
type MaclawHubBotRole struct {
	Mode     string `json:"mode,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// MaclawHubBotRoles is the per-role provider choice Hub writes to MaClawSrv.
type MaclawHubBotRoles struct {
	Foreground  MaclawHubBotRole `json:"foreground,omitempty"`
	Background  MaclawHubBotRole `json:"background,omitempty"`
	ComputerUse MaclawHubBotRole `json:"computer_use,omitempty"`
	Grounder    MaclawHubBotRole `json:"grounder,omitempty"`
	// Decision is the model that decides what a message MEANS: a new
	// task, a supplement, the answer to the question the bot asked, or a
	// chat line. It is a role of its own because that question is asked
	// on every single message and it has to come back fast: the
	// foreground role is chosen for the conversation, not for a
	// classifier. An unset Decision follows the foreground role, which
	// is what every bot did before this role existed.
	Decision MaclawHubBotRole `json:"decision,omitempty"`
}

// MaclawLLMProfiles is the persisted model assignment.
// Coding-first default chain: CodingImplement (编码) follows Assistant when
// this struct is first created and Coding (审查) follows CodingImplement.
// Caption is optional: empty provider/model means Computer Use stays on
// heuristic/OCR/a11y labels when the chat model cannot see images.
// Horizon is optional: empty fields keep every long-horizon role on the
// coding chain (the coding model, or the review model when coding is unset).
// Foreground, Background, and ComputerUse follow Hub until a local pin.
//
// Cloud is the 云端 Agent default model. The pointer distinguishes three
// states a value cannot: nil (never configured) means the instances follow
// the assistant profile — the new default, resolved live at use time;
// InheritAssistant true follows the assistant explicitly; InheritAssistant
// false with an empty provider pins the Hub official model, and with a
// provider pushes that desktop provider to every instance. The legacy
// cloud_agent_llm_provider/model pair seeds this row on read so an upgrade
// keeps the configured pick.
//
// Cloud tasks split into 会话/编程 kinds, so the single row grew into three
// per-kind rows with the same pointer tri-state each: CloudChat follows the
// assistant, CloudCodingImplement (编码) follows CloudChat, and
// CloudCodingReview (审查) follows CloudCodingImplement — the coding-first
// chain the local 会话 → 编码 → 审查 assignment uses. A legacy Cloud row
// migrates into CloudChat on read; a never-configured row stays nil and
// nothing materializes it on save.
type MaclawLLMProfiles struct {
	Version   int              `json:"version"`
	Assistant MaclawLLMProfile `json:"assistant"`
	// Coding is the programming agent's review model (plans and documents).
	// It follows CodingImplement live and is pinned only when the operator
	// wants a separate review model (inherit_assistant false). A previously
	// saved review assignment loads here; a review-first config migrates that
	// pin into CodingImplement on read so the effective pair is unchanged.
	// CodingImplement is the primary coding model that edits files. Empty
	// means follow Assistant live at use time; nothing copies a parent into it
	// on load or save.
	Coding          MaclawLLMProfile `json:"coding"`
	CodingImplement MaclawLLMProfile `json:"coding_implement,omitempty"`
	Caption         MaclawLLMProfile `json:"caption,omitempty"`
	// Bubao is the steward's model. Nil means the MaClaw official auto band.
	// A custom pin is used only while that model is ready; rate-limit or
	// unavailability falls back to official auto without rewriting this row.
	Bubao *MaclawLLMProfile `json:"bubao,omitempty"`
	// Skydive is the voice-control actor's model: it watches the foreground
	// window and acts on the spoken command. Nil keeps the 会话 assistant
	// selection live at use time — the chain the rail feature always rode
	// on — and a pinned pair replaces it while it stays assigned. Unlike
	// the cloud rows there is no official pin, so any unassigned or
	// inherit row normalizes back to nil on save.
	Skydive *MaclawLLMProfile `json:"skydive,omitempty"`
	// MBot is the default model prefill for MBot settings when MBot has no
	// separate override. Nil keeps the local 会话 assistant selection live;
	// a pinned pair replaces that default without overriding an explicit
	// choice saved inside MBot settings. Unassigned or inherit rows
	// normalize back to nil on save.
	MBot *MaclawLLMProfile `json:"mbot,omitempty"`
	// Cloud is the pre-split single cloud default. The read path migrates it
	// into CloudChat; the next save clears it so the per-kind rows are the
	// only persisted form.
	Cloud                *MaclawLLMProfile        `json:"cloud,omitempty"`
	CloudChat            *MaclawLLMProfile        `json:"cloud_chat,omitempty"`
	CloudCodingReview    *MaclawLLMProfile        `json:"cloud_coding_review,omitempty"`
	CloudCodingImplement *MaclawLLMProfile        `json:"cloud_coding_implement,omitempty"`
	Horizon              MaclawLLMHorizonProfiles `json:"horizon,omitempty"`
	Foreground           MaclawLLMRoleAssignment  `json:"foreground,omitempty"`
	Background           MaclawLLMRoleAssignment  `json:"background,omitempty"`
	ComputerUse          MaclawLLMRoleAssignment  `json:"computer_use,omitempty"`
	// Grounder is the optional Computer Use grounding model: it turns a
	// click target named in words into a point. It never follows Hub; it is
	// used only when pinned (inherit_hub false plus a model). Unset keeps the
	// single-model behaviour.
	Grounder MaclawLLMRoleAssignment `json:"grounder,omitempty"`
	// Decision is the owner's own model for the question every message
	// asks: what does this message mean. It is separate from Foreground
	// so a small fast model can decide while the conversation stays on
	// the model the owner picked for talking. Unset means the service
	// decides, which is what every bot did before this row existed.
	Decision MaclawLLMRoleAssignment `json:"decision,omitempty"`
}

// MaclawLLMHorizonProfiles holds optional per-role model overrides for the
// long-horizon supervisor. Manager and Auditor are meant for a strong model,
// Executor for a cheaper one; each empty field falls back to the coding
// chain (the coding model, or the review model when coding is unset).
type MaclawLLMHorizonProfiles struct {
	Manager  MaclawLLMProfile `json:"manager,omitempty"`
	Auditor  MaclawLLMProfile `json:"auditor,omitempty"`
	Executor MaclawLLMProfile `json:"executor,omitempty"`
}

const (
	DefaultSubAgentConcurrency = 2
	MinSubAgentConcurrency     = 1
	MaxSubAgentConcurrency     = 10
)

type LLMPromptCacheConfig struct {
	Enabled                      bool   `json:"enabled"`
	OpenAIEnabled                *bool  `json:"openai_enabled,omitempty"`
	AnthropicEnabled             *bool  `json:"anthropic_enabled,omitempty"`
	StreamSynthesisEnabled       *bool  `json:"stream_synthesis_enabled,omitempty"`
	CacheDir                     string `json:"cache_dir,omitempty"`
	TTLSeconds                   int    `json:"ttl_seconds,omitempty"`
	MemoryMaxEntries             int    `json:"memory_max_entries,omitempty"`
	MemoryMaxBytes               int64  `json:"memory_max_bytes,omitempty"`
	DiskMaxBytes                 int64  `json:"disk_max_bytes,omitempty"`
	NormalizeDeterministicParams bool   `json:"normalize_deterministic_params,omitempty"`
	IgnoreModelField             bool   `json:"ignore_model_field,omitempty"`
	IgnoreUserField              bool   `json:"ignore_user_field,omitempty"`
	IgnoreMetadataField          bool   `json:"ignore_metadata_field,omitempty"`
	SingleflightWaitTimeoutMS    int    `json:"singleflight_wait_timeout_ms,omitempty"`
}

const (
	// DefaultAnswerCacheTTLDays is zero so answer reuse is opt-in. A positive
	// value enables caching for that many days.
	DefaultAnswerCacheTTLDays = 0
	MaxAnswerCacheTTLDays     = 365
)

// AnswerCacheConfig controls reusable, user-visible assistant answers. A
// separate config keeps its longer, human-oriented lifetime independent from
// low-level LLM request caching. TTLDays == 0 disables reuse.
type AnswerCacheConfig struct {
	Enabled bool `json:"enabled"`
	TTLDays int  `json:"ttl_days,omitempty"`
}

func DefaultAnswerCacheConfig() AnswerCacheConfig {
	return AnswerCacheConfig{Enabled: true, TTLDays: DefaultAnswerCacheTTLDays}
}

func (c AnswerCacheConfig) WithDefaults() AnswerCacheConfig {
	if c.TTLDays < 0 {
		c.TTLDays = 0
	}
	if c.TTLDays > MaxAnswerCacheTTLDays {
		c.TTLDays = MaxAnswerCacheTTLDays
	}
	return c
}

// CanReuseAnswers reports whether answer reuse is effective. The persisted
// Enabled switch remains a master opt-out; a zero TTL intentionally keeps the
// default configuration inactive.
func (c AnswerCacheConfig) CanReuseAnswers() bool {
	c = c.WithDefaults()
	return c.Enabled && c.TTLDays > 0
}

type ToolCacheMaintenanceConfig struct {
	Enabled          bool   `json:"enabled"`
	MaxBytes         int64  `json:"max_bytes,omitempty"`
	MinIntervalHours int    `json:"min_interval_hours,omitempty"`
	CleanOnStartup   bool   `json:"clean_on_startup"`
	CleanOnExit      bool   `json:"clean_on_exit"`
	LastCleanupAt    string `json:"last_cleanup_at,omitempty"`
}

func DefaultToolCacheMaintenanceConfig() ToolCacheMaintenanceConfig {
	return ToolCacheMaintenanceConfig{
		Enabled:          true,
		MaxBytes:         512 * 1024 * 1024,
		MinIntervalHours: 24,
		CleanOnStartup:   true,
		CleanOnExit:      true,
	}
}

func (c ToolCacheMaintenanceConfig) WithDefaults() ToolCacheMaintenanceConfig {
	defaults := DefaultToolCacheMaintenanceConfig()
	if c.MaxBytes <= 0 {
		c.MaxBytes = defaults.MaxBytes
	}
	if c.MinIntervalHours <= 0 {
		c.MinIntervalHours = defaults.MinIntervalHours
	}
	return c
}

const (
	DefaultSystemCleanupIntervalDays = 7
	DefaultSystemCleanupMaxBytes     = 1024 * 1024 * 1024
	MinSystemCleanupIntervalDays     = 1
	MaxSystemCleanupIntervalDays     = 365
	MaxSystemCleanupMaxBytes         = 1024 * 1024 * 1024 * 1024
)

// SystemCleanupConfig is the merged temp-file and tool-package cleanup policy.
// Enabled defaults on. IntervalDays defaults to a week. MaxBytes defaults to
// 1 GiB and is an extra trigger: a scheduled run still happens when the
// interval elapses, and an earlier run happens once the selected files are
// larger than MaxBytes.
type SystemCleanupConfig struct {
	Enabled            bool     `json:"enabled"`
	IntervalDays       int      `json:"interval_days,omitempty"`
	MaxBytes           int64    `json:"max_bytes,omitempty"`
	DisabledCategories []string `json:"disabled_categories,omitempty"`
	LastCleanupAt      string   `json:"last_cleanup_at,omitempty"`
}

func DefaultSystemCleanupConfig() SystemCleanupConfig {
	return SystemCleanupConfig{
		Enabled:      true,
		IntervalDays: DefaultSystemCleanupIntervalDays,
		MaxBytes:     DefaultSystemCleanupMaxBytes,
	}
}

func (c SystemCleanupConfig) WithDefaults() SystemCleanupConfig {
	if c.IntervalDays <= 0 {
		c.IntervalDays = DefaultSystemCleanupIntervalDays
	}
	if c.IntervalDays < MinSystemCleanupIntervalDays {
		c.IntervalDays = MinSystemCleanupIntervalDays
	}
	if c.IntervalDays > MaxSystemCleanupIntervalDays {
		c.IntervalDays = MaxSystemCleanupIntervalDays
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = DefaultSystemCleanupMaxBytes
	}
	if c.MaxBytes > MaxSystemCleanupMaxBytes {
		c.MaxBytes = MaxSystemCleanupMaxBytes
	}
	return c
}

func DefaultLLMPromptCacheConfig() LLMPromptCacheConfig {
	return LLMPromptCacheConfig{
		Enabled:                      true,
		OpenAIEnabled:                boolPtrValue(true),
		AnthropicEnabled:             boolPtrValue(true),
		StreamSynthesisEnabled:       boolPtrValue(true),
		CacheDir:                     DefaultLLMPromptCacheDir(),
		TTLSeconds:                   1800,
		MemoryMaxEntries:             256,
		MemoryMaxBytes:               8 * 1024 * 1024,
		DiskMaxBytes:                 64 * 1024 * 1024,
		NormalizeDeterministicParams: true,
		IgnoreModelField:             true,
		IgnoreUserField:              true,
		IgnoreMetadataField:          true,
		SingleflightWaitTimeoutMS:    15000,
	}
}

func DefaultLLMPromptCacheDir() string {
	return filepath.Join(MaclawDefaultBaseDir(), "llm_prompt_cache")
}

func boolPtrValue(v bool) *bool {
	return &v
}

// UnmarshalJSON seeds the default-enabled prompt cache before decoding so a
// partial llm_prompt_cache object that omits "enabled" stays enabled, while an
// explicit "enabled": false is preserved as the user's opt-out.
func (c *LLMPromptCacheConfig) UnmarshalJSON(data []byte) error {
	type alias LLMPromptCacheConfig
	*c = DefaultLLMPromptCacheConfig()
	return json.Unmarshal(data, (*alias)(c))
}

func (c LLMPromptCacheConfig) WithDefaults() LLMPromptCacheConfig {
	defaults := DefaultLLMPromptCacheConfig()
	if c.OpenAIEnabled == nil {
		c.OpenAIEnabled = defaults.OpenAIEnabled
	}
	if c.AnthropicEnabled == nil {
		c.AnthropicEnabled = defaults.AnthropicEnabled
	}
	if c.StreamSynthesisEnabled == nil {
		c.StreamSynthesisEnabled = defaults.StreamSynthesisEnabled
	}
	if !c.EffectiveOpenAIEnabled() && !c.EffectiveAnthropicEnabled() && !c.EffectiveStreamSynthesisEnabled() {
		c.Enabled = false
	}
	if strings.TrimSpace(c.CacheDir) == "" {
		c.CacheDir = defaults.CacheDir
	} else {
		c.CacheDir = ExpandLLMPromptCacheDir(c.CacheDir)
	}
	if c.TTLSeconds <= 0 {
		c.TTLSeconds = defaults.TTLSeconds
	}
	if c.MemoryMaxEntries <= 0 {
		c.MemoryMaxEntries = defaults.MemoryMaxEntries
	}
	if c.MemoryMaxBytes <= 0 {
		c.MemoryMaxBytes = defaults.MemoryMaxBytes
	}
	if c.DiskMaxBytes <= 0 {
		c.DiskMaxBytes = defaults.DiskMaxBytes
	}
	if c.SingleflightWaitTimeoutMS <= 0 {
		c.SingleflightWaitTimeoutMS = defaults.SingleflightWaitTimeoutMS
	}
	return c
}

func ExpandLLMPromptCacheDir(dir string) string {
	dir = strings.TrimSpace(os.ExpandEnv(dir))
	if dir == "" {
		return DefaultLLMPromptCacheDir()
	}
	return filepath.Clean(ExpandHomePath(dir))
}

func (c LLMPromptCacheConfig) EffectiveCacheDir() string {
	return ExpandLLMPromptCacheDir(c.CacheDir)
}

func (c LLMPromptCacheConfig) EffectiveOpenAIEnabled() bool {
	return c.OpenAIEnabled == nil || *c.OpenAIEnabled
}

func (c LLMPromptCacheConfig) EffectiveAnthropicEnabled() bool {
	return c.AnthropicEnabled == nil || *c.AnthropicEnabled
}

func (c LLMPromptCacheConfig) EffectiveStreamSynthesisEnabled() bool {
	return c.StreamSynthesisEnabled == nil || *c.StreamSynthesisEnabled
}

func (c LLMPromptCacheConfig) Options() LLMPromptCacheOptions {
	c = c.WithDefaults()
	return LLMPromptCacheOptions{
		Enabled:                      c.Enabled,
		NormalizeDeterministicParams: c.NormalizeDeterministicParams,
		IgnoreModelField:             c.IgnoreModelField,
		IgnoreUserField:              c.IgnoreUserField,
		IgnoreMetadataField:          c.IgnoreMetadataField,
	}
}

// DefaultOCRModelTier is the PP-OCRv6 model size used when none is configured.
// Mirrors ocr.DefaultModelTier (kept as a literal to avoid a corelib→ocr
// import just for a constant).
const DefaultOCRModelTier = "small"

// NormalizeOCRModelTier returns a valid OCR model tier, mapping empty or
// unknown values to DefaultOCRModelTier.
func NormalizeOCRModelTier(tier string) string {
	switch strings.TrimSpace(tier) {
	case "tiny", "small", "medium":
		return strings.TrimSpace(tier)
	default:
		return DefaultOCRModelTier
	}
}

func NormalizeSubAgentConcurrency(n int) int {
	if n <= 0 {
		return DefaultSubAgentConcurrency
	}
	if n < MinSubAgentConcurrency {
		return MinSubAgentConcurrency
	}
	if n > MaxSubAgentConcurrency {
		return MaxSubAgentConcurrency
	}
	return n
}

// IsShowAppEntryEnabled reports whether the MaClaw Apps sidebar entry is shown.
// Default false when the field has never been set (nil): the entry is opt-in.
func (c AppConfig) IsShowAppEntryEnabled() bool {
	return c.ShowAppEntry != nil && *c.ShowAppEntry
}

// IsPluginsEnabled reports whether the go_module plugin feature is enabled.
// Default false when the field has never been set (nil).
func (c AppConfig) IsPluginsEnabled() bool {
	return c.PluginsEnabled != nil && *c.PluginsEnabled
}

// IsRemoteDeviceConnectEnabled reports whether this machine accepts remote
// control from same-account devices. Defaults to true when never set (nil).
func (c AppConfig) IsRemoteDeviceConnectEnabled() bool {
	return c.RemoteDeviceConnectEnabled == nil || *c.RemoteDeviceConnectEnabled
}

// DatabaseToolIsEnabled is the master kill switch for the shared database
// tool. Default true when the field has never been set (nil).
func (c AppConfig) DatabaseToolIsEnabled() bool {
	return c.DatabaseToolEnabled == nil || *c.DatabaseToolEnabled
}

// DataOntologyIsEnabled reports whether dataset ontology is on.
// Nil and false stay off.
func (c AppConfig) DataOntologyIsEnabled() bool {
	return c.DataOntologyEnabled != nil && *c.DataOntologyEnabled
}

func (c AppConfig) IsIMProgressNudgeEnabled() bool {
	return c.IMProgressNudgeEnabled == nil || *c.IMProgressNudgeEnabled
}

// IsKnowledgeAutoRecallEnabled reports whether knowledge auto-recall is on.
// Default true when the field has never been set (nil).
func (c AppConfig) IsKnowledgeAutoRecallEnabled() bool {
	return c.KnowledgeAutoRecallEnabled == nil || *c.KnowledgeAutoRecallEnabled
}

// DefaultKnowledgeAutoRecallMinScore is retained for config compatibility.
const DefaultKnowledgeAutoRecallMinScore = 0.3

// EffectiveKnowledgeAutoRecallMinScore returns the configured min score or default.
func (c AppConfig) EffectiveKnowledgeAutoRecallMinScore() float64 {
	if c.KnowledgeAutoRecallMinScore > 0 {
		return c.KnowledgeAutoRecallMinScore
	}
	return DefaultKnowledgeAutoRecallMinScore
}

// IsSkillEvolutionEnabled returns whether automatic skill evolution after runs
// is allowed. It is default-on (2026-12-19): a missing field means enabled,
// and only an explicit false is an opt-out.
// Does not consult the env kill switch — callers should also check
// skill.EvolutionEnvDisabled() when applicable.
func (c AppConfig) IsSkillEvolutionEnabled() bool {
	return c.SkillEvolutionEnabled == nil || *c.SkillEvolutionEnabled
}

// ApplySkillEvolutionDefaultMigration brings an install that predates the
// default-on flip onto the new default, once.
//
// Behavior:
//   - If SkillEvolutionDefaultMigrated is already true → no-op.
//   - A stored false is turned on, unless storedChoiceIsExplicit says it was
//     set on its own after the defaults were seeded (configdb.KeySetAfterSeed):
//     that is a choice somebody made before the flip (the settings switch, the
//     TUI's --persist, the manage_skill tool) and is kept.
//   - An absent key is on either way.
//   - SkillEvolutionDefaultMigrated is set, so a user who turns the switch
//     off afterwards keeps that choice.
//
// Returns true when cfg changed.
func ApplySkillEvolutionDefaultMigration(cfg *AppConfig, storedChoiceIsExplicit bool) bool {
	if cfg == nil || cfg.SkillEvolutionDefaultMigrated {
		return false
	}
	cfg.SkillEvolutionDefaultMigrated = true
	if cfg.SkillEvolutionEnabled == nil || !storedChoiceIsExplicit {
		cfg.SetSkillEvolutionEnabled(true)
	}
	return true
}

// SetSkillEvolutionEnabled sets the SkillEvolutionEnabled pointer field.
func (c *AppConfig) SetSkillEvolutionEnabled(v bool) {
	if c == nil {
		return
	}
	c.SkillEvolutionEnabled = &v
}

// ApplyVectorSearchDefaultMigration repairs a stored false on
// VectorSearchEnabled once when it was written as part of a seed or bulk
// write rather than on its own (configdb.KeySetAfterSeed).
//
// Returns true when cfg changed.
func ApplyVectorSearchDefaultMigration(cfg *AppConfig, storedChoiceIsExplicit bool) bool {
	if cfg == nil || cfg.VectorSearchDefaultMigrated {
		return false
	}
	cfg.VectorSearchDefaultMigrated = true
	if !cfg.VectorSearchEnabled && !storedChoiceIsExplicit {
		cfg.VectorSearchEnabled = true
	}
	return true
}

// ApplyVisionProbeImagesMigration drops negative vision-probe verdicts that
// were recorded before request building stopped flattening media blocks.
// Such a probe could only see a text-only request, so its negative answer
// says nothing about the model. Positives stay untouched; a provider whose
// model history exists treats the dropped model as unknown again and the
// normal vision probe re-tests it with a real image. Returns true when cfg
// changed.
func ApplyVisionProbeImagesMigration(cfg *AppConfig) bool {
	if cfg == nil || cfg.VisionProbeImagesMigrated {
		return false
	}
	cfg.VisionProbeImagesMigrated = true
	for i := range cfg.MaclawLLMProviders {
		provider := &cfg.MaclawLLMProviders[i]
		if len(provider.VisionTestedModels) == 0 {
			continue
		}
		confirmed := make(map[string]struct{}, len(provider.VisionModels))
		for _, model := range provider.VisionModels {
			if key := strings.ToLower(strings.TrimSpace(model)); key != "" {
				confirmed[key] = struct{}{}
			}
		}
		kept := make([]string, 0, len(provider.VisionTestedModels))
		droppedDefault := ""
		for _, tested := range provider.VisionTestedModels {
			model := strings.TrimSpace(tested)
			if model == "" {
				continue
			}
			if _, ok := confirmed[strings.ToLower(model)]; !ok {
				if len(provider.VisionModels) == 0 && strings.EqualFold(strings.TrimSpace(provider.Model), model) {
					droppedDefault = model
				}
				continue
			}
			kept = append(kept, model)
		}
		provider.VisionTestedModels = kept
		// When the dropped negative was the provider's only vision record,
		// the legacy boolean false is all that remains and would keep the
		// default model locked as unsupported. An explicit auto row marks it
		// unknown/probe-eligible without changing providers that never had a
		// vision record.
		if droppedDefault != "" {
			hasAutoRow := false
			for _, item := range provider.VisionByModel {
				if strings.EqualFold(strings.TrimSpace(item.Model), droppedDefault) {
					hasAutoRow = true
					break
				}
			}
			if !hasAutoRow {
				provider.VisionByModel = append(provider.VisionByModel, ModelVision{Model: droppedDefault, Override: "auto"})
			}
		}
	}
	return true
}

// IsSkillMaintenanceObservationEnabled reports whether read-only maintenance
// observation and experience collection are enabled. Nil defaults to true.
func (c AppConfig) IsSkillMaintenanceObservationEnabled() bool {
	return c.SkillMaintenanceObservationEnabled == nil || *c.SkillMaintenanceObservationEnabled
}

// SetSkillMaintenanceObservationEnabled persists the observation switch.
func (c *AppConfig) SetSkillMaintenanceObservationEnabled(v bool) {
	if c == nil {
		return
	}
	c.SkillMaintenanceObservationEnabled = &v
}

const DefaultSkillEvolutionMaxConcurrentWorkers = 2

const (
	DefaultSkillEvolutionWorkerTimeoutSeconds = 180
	MinSkillEvolutionWorkerTimeoutSeconds     = 30
	MaxSkillEvolutionWorkerTimeoutSeconds     = 30 * 60
)

// EffectiveSkillEvolutionMaxConcurrentWorkers returns a bounded worker count.
func (c AppConfig) EffectiveSkillEvolutionMaxConcurrentWorkers() int {
	v := c.SkillEvolutionMaxConcurrentWorkers
	if v <= 0 {
		return DefaultSkillEvolutionMaxConcurrentWorkers
	}
	if v > 16 {
		return 16
	}
	return v
}

// EffectiveSkillEvolutionWorkerTimeoutSeconds returns a bounded worker
// timeout. Keeping this policy in AppConfig gives GUI and headless callers the
// same deadline semantics.
func (c AppConfig) EffectiveSkillEvolutionWorkerTimeoutSeconds() int {
	v := c.SkillEvolutionWorkerTimeoutSeconds
	if v < MinSkillEvolutionWorkerTimeoutSeconds || v > MaxSkillEvolutionWorkerTimeoutSeconds {
		return DefaultSkillEvolutionWorkerTimeoutSeconds
	}
	return v
}

// EmbedHWAccelEnabled returns the persisted prefer-NPU flag (default true).
func (c AppConfig) EmbedHWAccelEnabled() bool {
	return c.EmbedHWAccel == nil || *c.EmbedHWAccel
}

// SetEmbedHWAccel sets the persisted prefer-NPU flag.
func (c *AppConfig) SetEmbedHWAccel(v bool) {
	if c == nil {
		return
	}
	c.EmbedHWAccel = &v
}

// IsSkillAutoUploadEnabled returns whether automatic SkillMarket upload is
// allowed once a skill reaches the success-run threshold. It is opt-in: a
// missing field is disabled.
func (c AppConfig) IsSkillAutoUploadEnabled() bool {
	return c.SkillAutoUploadEnabled != nil && *c.SkillAutoUploadEnabled
}

// SetSkillAutoUploadEnabled sets the SkillAutoUploadEnabled pointer field.
func (c *AppConfig) SetSkillAutoUploadEnabled(v bool) {
	if c == nil {
		return
	}
	c.SkillAutoUploadEnabled = &v
}

// DefaultSkillAutoUploadMinSuccesses is the default number of successful runs
// required before a skill is auto-uploaded to SkillMarket.
const DefaultSkillAutoUploadMinSuccesses = 3

// EffectiveSkillAutoUploadMinSuccesses returns the configured threshold or the
// default when the configured value is not positive.
func (c AppConfig) EffectiveSkillAutoUploadMinSuccesses() int {
	if c.SkillAutoUploadMinSuccesses > 0 {
		return c.SkillAutoUploadMinSuccesses
	}
	return DefaultSkillAutoUploadMinSuccesses
}

// CapabilityMarketPolicy controls enterprise capability discovery and install behavior.
type CapabilityMarketPolicy struct {
	ViewMode              string                                  `json:"view_mode,omitempty"`
	PreferredUploadTarget string                                  `json:"preferred_upload_target,omitempty"`
	EnterpriseOnlyInstall *bool                                   `json:"enterprise_only_install,omitempty"`
	EnterpriseOnlySearch  *bool                                   `json:"enterprise_only_search,omitempty"`
	ManagedDeployment     CapabilityManagedDeploymentPolicy       `json:"managed_deployment,omitempty"`
	RecommendedCapability CapabilityRecommendedCapabilityPolicy   `json:"recommended_capability,omitempty"`
	UpdatePolicy          CapabilityUpdatePolicy                  `json:"update_policy,omitempty"`
	SourcePriority        map[string]int                          `json:"source_priority,omitempty"`
	ResourceTypes         map[string]CapabilityResourceTypePolicy `json:"resource_types,omitempty"`
}

type CapabilityManagedDeploymentPolicy struct {
	Enabled              *bool `json:"enabled,omitempty"`
	RetryIntervalMinutes int   `json:"retry_interval_minutes,omitempty"`
	ReinstallIfRemoved   *bool `json:"reinstall_if_removed,omitempty"`
}

type CapabilityRecommendedCapabilityPolicy struct {
	Enabled          *bool `json:"enabled,omitempty"`
	AllowUserDismiss *bool `json:"allow_user_dismiss,omitempty"`
}
type CapabilityUpdatePolicy struct {
	EnterpriseHub CapabilitySourceUpdatePolicy `json:"enterprise_hub,omitempty"`
	HubCenter     CapabilitySourceUpdatePolicy `json:"hubcenter,omitempty"`
}

type CapabilitySourceUpdatePolicy struct {
	Default               string   `json:"default,omitempty"`
	FreeCapability        string   `json:"free_capability,omitempty"`
	PaidCapability        string   `json:"paid_capability,omitempty"`
	LicenseOrPriceChanged string   `json:"license_or_price_changed,omitempty"`
	ApplyTo               []string `json:"apply_to,omitempty"`
	Options               []string `json:"options,omitempty"`
}

type CapabilityResourceTypePolicy struct {
	AllowedSources          []string `json:"allowed_sources,omitempty"`
	DefaultSources          []string `json:"default_sources,omitempty"`
	UserConfigurableSources []string `json:"user_configurable_sources,omitempty"`
}

func DefaultCapabilityMarketPolicy() CapabilityMarketPolicy {
	enterpriseOnlyInstall := false
	enterpriseOnlySearch := false
	managedEnabled := true
	reinstallIfRemoved := true
	recommendedEnabled := true
	allowUserDismiss := true
	return CapabilityMarketPolicy{
		ViewMode:              "merged",
		PreferredUploadTarget: CapabilitySourceHubCenter,
		EnterpriseOnlyInstall: &enterpriseOnlyInstall,
		EnterpriseOnlySearch:  &enterpriseOnlySearch,
		ManagedDeployment: CapabilityManagedDeploymentPolicy{
			Enabled:              &managedEnabled,
			RetryIntervalMinutes: 60,
			ReinstallIfRemoved:   &reinstallIfRemoved,
		},
		RecommendedCapability: CapabilityRecommendedCapabilityPolicy{
			Enabled:          &recommendedEnabled,
			AllowUserDismiss: &allowUserDismiss,
		},
		UpdatePolicy: CapabilityUpdatePolicy{
			EnterpriseHub: CapabilitySourceUpdatePolicy{
				Default: "auto_update_approved",
				ApplyTo: []string{"managed_deployments", "installed_enterprise_capabilities", "recommended_capabilities_installed_by_user"},
			},
			HubCenter: CapabilitySourceUpdatePolicy{
				FreeCapability:        "auto_update",
				PaidCapability:        "require_license_and_purchase_policy",
				LicenseOrPriceChanged: "require_admin_or_purchase_policy",
				Options:               []string{"auto_update_disabled", "notify_admin", "auto_import_pending_review", "auto_update_patch_only", "auto_update_trusted_publisher"},
			},
		},
		SourcePriority: map[string]int{
			"enterprise_hub": 100,
			"hubcenter":      80,
			"clawhub":        40,
			"github":         20,
		},
		ResourceTypes: map[string]CapabilityResourceTypePolicy{
			"skill": {
				AllowedSources:          []string{"enterprise_hub", "hubcenter", "clawhub", "github"},
				DefaultSources:          []string{"enterprise_hub", "hubcenter"},
				UserConfigurableSources: []string{"clawhub", "github"},
			},
			"mcp": {
				AllowedSources: []string{"enterprise_hub", "hubcenter"},
				DefaultSources: []string{"enterprise_hub"},
			},
		},
	}
}

func (p CapabilityMarketPolicy) WithDefaults() CapabilityMarketPolicy {
	defaults := DefaultCapabilityMarketPolicy()
	if strings.TrimSpace(p.ViewMode) == "" {
		p.ViewMode = defaults.ViewMode
	}
	p.PreferredUploadTarget = NormalizeCapabilityUploadTarget(firstNonEmptyCapabilityPolicyString(p.PreferredUploadTarget, defaults.PreferredUploadTarget))
	if p.EnterpriseOnlyInstall == nil {
		p.EnterpriseOnlyInstall = defaults.EnterpriseOnlyInstall
	}
	if p.EnterpriseOnlySearch == nil {
		p.EnterpriseOnlySearch = defaults.EnterpriseOnlySearch
	}
	if p.ManagedDeployment.Enabled == nil {
		p.ManagedDeployment.Enabled = defaults.ManagedDeployment.Enabled
	}
	if p.ManagedDeployment.RetryIntervalMinutes <= 0 {
		p.ManagedDeployment.RetryIntervalMinutes = defaults.ManagedDeployment.RetryIntervalMinutes
	}
	if p.ManagedDeployment.ReinstallIfRemoved == nil {
		p.ManagedDeployment.ReinstallIfRemoved = defaults.ManagedDeployment.ReinstallIfRemoved
	}
	if p.RecommendedCapability.Enabled == nil {
		p.RecommendedCapability.Enabled = defaults.RecommendedCapability.Enabled
	}
	if p.RecommendedCapability.AllowUserDismiss == nil {
		p.RecommendedCapability.AllowUserDismiss = defaults.RecommendedCapability.AllowUserDismiss
	}
	if strings.TrimSpace(p.UpdatePolicy.EnterpriseHub.Default) == "" && len(p.UpdatePolicy.EnterpriseHub.ApplyTo) == 0 {
		p.UpdatePolicy.EnterpriseHub = defaults.UpdatePolicy.EnterpriseHub
	}
	if strings.TrimSpace(p.UpdatePolicy.HubCenter.FreeCapability) == "" && strings.TrimSpace(p.UpdatePolicy.HubCenter.PaidCapability) == "" {
		p.UpdatePolicy.HubCenter = defaults.UpdatePolicy.HubCenter
	}
	if len(p.SourcePriority) == 0 {
		p.SourcePriority = defaults.SourcePriority
	}
	if len(p.ResourceTypes) == 0 {
		p.ResourceTypes = defaults.ResourceTypes
	}
	return p
}

func NormalizeCapabilityUploadTarget(target string) string {
	switch strings.TrimSpace(strings.ToLower(target)) {
	case "hub", "enterprise", "enterprisehub", "enterprise_hub":
		return CapabilitySourceEnterpriseHub
	case "hubcenter", "hub_center", "skillhub", "skill_hub", "market":
		return CapabilitySourceHubCenter
	default:
		return CapabilitySourceHubCenter
	}
}

func (p CapabilityMarketPolicy) EffectivePreferredUploadTarget() string {
	return NormalizeCapabilityUploadTarget(firstNonEmptyCapabilityPolicyString(p.PreferredUploadTarget, CapabilitySourceHubCenter))
}

func (p CapabilityMarketPolicy) UploadTargets(hasEnterpriseHub bool) []string {
	preferred := p.WithDefaults().EffectivePreferredUploadTarget()
	if preferred == CapabilitySourceEnterpriseHub {
		if hasEnterpriseHub {
			return []string{CapabilitySourceEnterpriseHub}
		}
		return nil
	}
	if hasEnterpriseHub {
		return []string{CapabilitySourceHubCenter, CapabilitySourceEnterpriseHub}
	}
	return []string{CapabilitySourceHubCenter}
}

func firstNonEmptyCapabilityPolicyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (p CapabilityMarketPolicy) EffectiveEnterpriseOnlyInstall() bool {
	if p.EnterpriseOnlyInstall == nil {
		return false
	}
	return *p.EnterpriseOnlyInstall
}

// ErrEnterpriseOnlyInstall is the canonical error message returned when
// enterprise-only-install policy blocks a non-enterprise source.
// Frontend localizeHubError matches this string for i18n display.
const ErrEnterpriseOnlyInstall = "enterprise policy only allows installing skills from enterprise Hub"

// RejectNonEnterpriseInstall checks if the enterprise-only-install policy
// should block installation from the given source. Returns ("", false) if
// installation is allowed, or (reason, true) if blocked.
// hubURL is the configured RemoteHubURL — empty means no enterprise Hub configured.
func (p CapabilityMarketPolicy) RejectNonEnterpriseInstall(source, hubURL string) (string, bool) {
	if strings.EqualFold(strings.TrimSpace(source), "enterprise_hub") {
		return "", false
	}
	if strings.TrimSpace(hubURL) == "" {
		return "", false
	}
	if !p.WithDefaults().EffectiveEnterpriseOnlyInstall() {
		return "", false
	}
	return ErrEnterpriseOnlyInstall, true
}

func (p CapabilityMarketPolicy) EffectiveEnterpriseOnlySearch() bool {
	if p.EnterpriseOnlySearch == nil {
		return false
	}
	return *p.EnterpriseOnlySearch
}

// MISDataConfig stores the MaClawDataSrv connection used by MaClaw UI and agent tools.
type MISDataConfig struct {
	Enabled  bool   `json:"enabled"`
	Endpoint string `json:"endpoint,omitempty"`
	Token    string `json:"token,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
	UserID   string `json:"user_id,omitempty"`
	Role     string `json:"role,omitempty"`
}

func (c MISDataConfig) WithDefaults() MISDataConfig {
	if strings.TrimSpace(c.Endpoint) == "" {
		c.Endpoint = "http://127.0.0.1:18180"
	}
	if strings.TrimSpace(c.TenantID) == "" {
		c.TenantID = "default"
	}
	if strings.TrimSpace(c.UserID) == "" {
		c.UserID = "maclaw"
	}
	if strings.TrimSpace(c.Role) == "" {
		c.Role = "data_user"
	}
	return c
}

// GroupDiscussionConfig controls current-Hub MaClaw-to-MaClaw consultations.
// The feature is intentionally scoped to the current Hub and does not imply
// HubCenter or public discovery participation.
type GroupDiscussionConfig struct {
	Enabled                          bool     `json:"enabled"`
	Discoverable                     bool     `json:"discoverable"`
	Availability                     string   `json:"availability,omitempty"`
	SuggestConsultation              bool     `json:"suggest_consultation"`
	ConfirmBeforeStart               bool     `json:"confirm_before_start"`
	DisplayName                      string   `json:"display_name,omitempty"`
	SecurityGroupID                  string   `json:"security_group_id,omitempty"`
	Skills                           []string `json:"skills,omitempty"`
	Description                      string   `json:"description,omitempty"`
	ModelVisibility                  string   `json:"model_visibility,omitempty"`
	Languages                        []string `json:"languages,omitempty"`
	InvitePolicy                     string   `json:"invite_policy,omitempty"`
	AllowSecurityGroupFreeDiscussion bool     `json:"allow_security_group_free_discussion"`
	UseCrossAgentExperience          *bool    `json:"use_cross_agent_experience,omitempty"`
	AllowedRoles                     []string `json:"allowed_roles,omitempty"`
	MaxRiskLevel                     string   `json:"max_risk_level,omitempty"`
	ContextPolicy                    string   `json:"context_policy,omitempty"`
	RejectWhenDND                    bool     `json:"reject_when_dnd"`
	MaxRounds                        int      `json:"max_rounds,omitempty"`
	TimeoutSeconds                   int      `json:"timeout_seconds,omitempty"`
	ConcurrentLimit                  int      `json:"concurrent_limit,omitempty"`
	ContributionScore                float64  `json:"contribution_score,omitempty"`
	ContributionEvidence             int      `json:"contribution_evidence,omitempty"`
	SensitiveQueryPolicy             string   `json:"sensitive_query_policy,omitempty"`
	AuthRequestSoundPreset           string   `json:"auth_request_sound_preset,omitempty"`
	AuthRequestSoundMuted            bool     `json:"auth_request_sound_muted,omitempty"`
}

func (gd GroupDiscussionConfig) CrossAgentExperienceEnabled() bool {
	return gd.UseCrossAgentExperience == nil || *gd.UseCrossAgentExperience
}

func (c AppConfig) MarshalJSON() ([]byte, error) {
	type appConfigAlias AppConfig
	return json.Marshal(appConfigAlias(c))
}

func (c *AppConfig) UnmarshalJSON(data []byte) error {
	// Set defaults first, then let json.Unmarshal overwrite with actual values.
	// Fields present in JSON override defaults; absent fields keep defaults.
	// No *bool tricks, no rawConfig map checks, no dual-layer logic.
	//
	// K18 note: PetVariant / PetVariantMigrated are intentionally NOT default-true
	// seeds here. Absent fields stay empty/false so legacy configs can be migrated
	// to classic. Brand-new installs call ApplyNewInstallPetDefaults.
	*c = AppConfigDefaults()

	type alias AppConfig
	if err := json.Unmarshal(data, (*alias)(c)); err != nil {
		return err
	}
	// AppConfigDefaults seeds current-version values before decoding. Only the
	// historical `.ppt`-only policy is eligible for the one-time scope
	// migration. A missing marker alone is not enough: treating every older or
	// partial JSON document as pre-migration would make the marker fail the
	// normal default-true round-trip contract and needlessly rewrite configs
	// which already resolve to the full current default.
	var rawFields map[string]json.RawMessage
	if json.Unmarshal(data, &rawFields) == nil {
		if _, present := rawFields["office_read_scope_migrated"]; !present && rawOfficeReadFormatsAreHistoricPPTOnly(rawFields["office_read_formats"]) {
			c.OfficeReadScopeMigrated = false
		}
	}

	// Post-unmarshal normalization (not default-value logic, just clamping/validation).
	c.SubAgentConcurrency = NormalizeSubAgentConcurrency(c.SubAgentConcurrency)
	c.BubaoMaxConcurrentTasks = NormalizeBubaoMaxConcurrentTasks(c.BubaoMaxConcurrentTasks)
	c.ensureDefaultProject()
	c.applyGroupDiscussionFieldDefaults()
	c.LLMPromptCache = c.LLMPromptCache.WithDefaults()
	c.AnswerCache = c.AnswerCache.WithDefaults()
	c.ToolCacheMaintenance = c.ToolCacheMaintenance.WithDefaults()
	c.SystemCleanup = c.SystemCleanup.WithDefaults()
	c.CapabilityMarketPolicy = c.CapabilityMarketPolicy.WithDefaults()
	return nil
}

// rawOfficeReadFormatsAreHistoricPPTOnly detects the only legacy rollout
// shape that should be promoted automatically. It operates on the source JSON
// rather than the default-seeded config so a missing formats key remains the
// current six-format default rather than being mistaken for historic policy.
func rawOfficeReadFormatsAreHistoricPPTOnly(raw json.RawMessage) bool {
	var formats []string
	if len(raw) == 0 || json.Unmarshal(raw, &formats) != nil || len(formats) != 1 {
		return false
	}
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(formats[0])), ".") == "ppt"
}

// AppConfigDefaults returns an AppConfig with all default-true booleans and
// struct defaults pre-filled. This is the single source of truth for field
// defaults — no other code path needs to repeat these values.
func AppConfigDefaults() AppConfig {
	return AppConfig{
		MaclawRoleDescription: DefaultMaclawRoleDescription,
		ShowAssistantEntry:    true,
		// ShowAppEntry left nil: absent/nil means disabled (default-off).
		ShowCodex:           true,
		HardwareWelcomeText: "Hello, Maclaw",
		// Keep configuration defaults independent of the TTS runtime package;
		// corelib/tts already depends on corelib model packages and importing it
		// here would create a package cycle. This is the stable Kokoro voice ID.
		HardwareWelcomeVoiceID:   "af_heart",
		HardwareVolume:           70,
		HardwareBrightness:       70,
		ShowOpenCode:             true,
		ShowCodeBuddy:            true,
		ShowIFlow:                true,
		ShowKilo:                 true,
		PowerOptimization:        true,
		YoloModeAllowed:          true,
		SmartRouteEnabled:        true,
		SemanticToolScopeRouting: DefaultSemanticToolScopeRoutingConfig(),
		GossipEnabled:            true,
		GossipAutoPublish:        true,
		FileOutboundEnabled:      true,
		ImageOutboundEnabled:     true,
		CheckUpdateOnStartup:     true,
		SilentUpdateEnabled:      true,
		VectorSearchEnabled:      true,
		// OfficeRead is the default text extractor for every supported Office
		// format. The legacy engine and the per-format allowlist remain available
		// for an immediate global or narrow rollback.
		OfficeReadEngine:        "officeread",
		OfficeReadFormats:       []string{"doc", "docx", "ppt", "pptx", "xls", "xlsx"},
		OfficeReadScopeMigrated: true,
		OfficeReadFallback:      boolPtrValue(true),
		OfficeReadEmitMarkdown:  boolPtrValue(false),
		ASREnabled:              true,
		OCREnabled:              true,
		// 故障报告 session defaults on (2026-12-22): the About panel toggle
		// renders on; an explicit off persists (the field has no omitempty).
		BugReportEnabled:           true,
		OCRModelTier:               DefaultOCRModelTier,
		FormulaEnabled:             true,
		LatexTinyTeXEnabled:        true,
		DiarizationEnabled:         true,
		ASRVoiceCorrectionEnabled:  true,
		TTSEnabled:                 true,
		ScreenParsingEnabled:       boolPtrValue(true),
		ChatBubblesEnabled:         boolPtrValue(true),
		PreviewAutoOpen:            boolPtrValue(true),
		ComputerUseEnabled:         boolPtrValue(true),
		IMProgressNudgeEnabled:     boolPtrValue(true),
		KnowledgeAutoRecallEnabled: boolPtrValue(true),
		// Definition mutation is on by default (2026-12-19); remote
		// publication stays opt-in. Seed explicit values so a client or an
		// older decoder cannot change the policy by how it treats an absent
		// pointer. An operator opt-out (explicit false) still wins on load.
		SkillEvolutionEnabled:  boolPtrValue(true),
		SkillAutoUploadEnabled: boolPtrValue(false),
		// The review-slot advisor is on by default (2026-12-18). Seeding the
		// pointer explicitly mirrors IsCodingAdvisorEnabled's nil->true read
		// semantics; an operator's explicit false still wins on load.
		CodingAdvisorEnabled: boolPtrValue(true),
		// Post-turn final review is on by default (2026-12-27) and skips when
		// coding and review share the same model. An explicit false still wins.
		CodingFinalReviewEnabled: boolPtrValue(true),
		// Shared agent loop: new installs divert eligible chat/background turns
		// to corelib/agent.RunLoop. Existing installs are migrated once via
		// ApplySharedAgentLoopMigration (sets SharedAgentLoopMigrated).
		SharedAgentLoopEnabled:  true,
		SharedAgentLoopMigrated: true, // new installs need no later migration
		// PetSkin only — PetVariant/Migrated intentionally zero here.
		// UnmarshalJSON uses these defaults for absent keys; seeding figurative
		// would silently upgrade every legacy install. First-run calls
		// ApplyNewInstallPetDefaults instead (K18).
		PetSkin:              "ragdoll",
		GroupDiscussion:      defaultGroupDiscussionConfig(),
		LLMPromptCache:       DefaultLLMPromptCacheConfig(),
		AnswerCache:          DefaultAnswerCacheConfig(),
		ToolCacheMaintenance: DefaultToolCacheMaintenanceConfig(),
		SystemCleanup:        DefaultSystemCleanupConfig(),
		Projects:             defaultProjects(),
		CurrentProject:       "default",
	}
}

// ApplyOfficeReadFullScopeMigration promotes the historical default `.ppt`
// allowlist to the current full OfficeRead scope once. It deliberately keeps
// an explicit legacy engine and other non-default partial allowlists intact:
// they are valid rollback choices. The caller owns persistence.
func ApplyOfficeReadFullScopeMigration(cfg *AppConfig) bool {
	if cfg == nil || cfg.OfficeReadScopeMigrated {
		return false
	}
	cfg.OfficeReadScopeMigrated = true
	if len(cfg.OfficeReadFormats) == 1 && strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cfg.OfficeReadFormats[0])), ".") == "ppt" {
		cfg.OfficeReadFormats = []string{"doc", "docx", "ppt", "pptx", "xls", "xlsx"}
	}
	return true
}

// ApplyNewInstallDiagnosticDefaults turns detailed logs and LLM trajectory on
// for a brand-new config. Both fields use omitempty, so they must not be
// seeded in AppConfigDefaults: a saved false is omitted, and the next load
// would treat that absence as the default and turn them back on. The GUI
// forces them on again at the first start of each local day.
func ApplyNewInstallDiagnosticDefaults(cfg *AppConfig) {
	if cfg == nil {
		return
	}
	cfg.LogDetailEnabled = true
	cfg.LLMTrajectoryLogging = true
}

// ApplyNewInstallPetDefaults sets figurative pet defaults for brand-new installs only.
// Must not be used as UnmarshalJSON seed (see K18 / AppConfigDefaults comment).
func ApplyNewInstallPetDefaults(cfg *AppConfig) {
	if cfg == nil {
		return
	}
	if strings.TrimSpace(cfg.PetSkin) == "" || strings.TrimSpace(cfg.PetSkin) == "clawmate" {
		cfg.PetSkin = "ragdoll"
	}
	// AppConfigDefaults seeds UnmarshalJSON as well. Set this only on new-install
	// creation paths so an explicit persisted false is never changed to true.
	cfg.PetEnabled = true
	cfg.PetVariant = "default"
	cfg.PetVariantMigrated = true
	cfg.PetFigurativeUpgradePromptPending = false
}

func (c *AppConfig) ensureDefaultProject() {
	if c.Projects != nil {
		return
	}
	c.Projects = defaultProjects()
	if strings.TrimSpace(c.CurrentProject) == "" {
		c.CurrentProject = "default"
	}
}

func defaultProjects() []ProjectConfig {
	home, _ := os.UserHomeDir()
	return []ProjectConfig{
		{Id: "default", Name: "Project 1", Path: home, YoloMode: false},
	}
}

func defaultGroupDiscussionConfig() GroupDiscussionConfig {
	gd := GroupDiscussionConfig{
		Enabled:             true,
		Discoverable:        true,
		SuggestConsultation: true,
		ConfirmBeforeStart:  true,
		RejectWhenDND:       true,
	}
	applyGroupDiscussionFieldDefaults(&gd)
	return gd
}

func (c *AppConfig) applyGroupDiscussionFieldDefaults() {
	applyGroupDiscussionFieldDefaults(&c.GroupDiscussion)
}

func applyGroupDiscussionFieldDefaults(gd *GroupDiscussionConfig) {
	if gd.Availability == "" {
		gd.Availability = "available"
	}
	if gd.InvitePolicy == "" {
		gd.InvitePolicy = "ask_always"
	}
	if gd.ContextPolicy == "" {
		gd.ContextPolicy = "summary_only"
	}
	if gd.MaxRiskLevel == "" {
		gd.MaxRiskLevel = "medium"
	}
	if gd.ModelVisibility == "" {
		gd.ModelVisibility = "class_only"
	}
	if gd.MaxRounds <= 0 {
		gd.MaxRounds = 3
	}
	if gd.TimeoutSeconds <= 0 {
		gd.TimeoutSeconds = 300
	}
	if gd.ConcurrentLimit <= 0 {
		gd.ConcurrentLimit = 1
	}
	if len(gd.AllowedRoles) == 0 {
		gd.AllowedRoles = []string{"observe", "speak", "review"}
	}
	if len(gd.Languages) == 0 {
		gd.Languages = []string{"zh-Hans"}
	}
	switch strings.ToLower(strings.TrimSpace(gd.SensitiveQueryPolicy)) {
	case "deny":
		gd.SensitiveQueryPolicy = "deny"
	case "allow":
		gd.SensitiveQueryPolicy = "allow"
	case "confirm":
		gd.SensitiveQueryPolicy = "confirm"
	default:
		gd.SensitiveQueryPolicy = "confirm"
	}
	switch strings.ToLower(strings.TrimSpace(gd.AuthRequestSoundPreset)) {
	case "classic", "soft", "bright", "pulse", "urgent":
		gd.AuthRequestSoundPreset = strings.ToLower(strings.TrimSpace(gd.AuthRequestSoundPreset))
	default:
		gd.AuthRequestSoundPreset = "classic"
	}
}

// AuxiliaryLLMConfig holds the configuration for a lightweight LLM used for
// background tasks: memory compression, skill repair, session search
// summarization, etc. Mirrors llm.AuxiliaryConfig but lives in corelib to
// avoid circular imports.
type AuxiliaryLLMConfig struct {
	URL           string `json:"url"`
	Key           string `json:"key"`
	Model         string `json:"model"`
	Protocol      string `json:"protocol,omitempty"`       // "openai" (default) or "anthropic"
	ContextLength int    `json:"context_length,omitempty"` // model context window; 0 inherits primary
}

// IsConfigured returns true if the auxiliary LLM has a URL and key set.
func (c AuxiliaryLLMConfig) IsConfigured() bool {
	return c.URL != "" && c.Key != ""
}

// ModelRouteConfig defines a model override for a specific task type.
// Used in AppConfig.ModelRoutes to route different task types to different models.
// Empty fields inherit from the primary LLM config.
type ModelRouteConfig struct {
	Model         string `json:"model"`                    // model name override (required)
	URL           string `json:"url,omitempty"`            // API URL override
	Key           string `json:"key,omitempty"`            // API key override
	Protocol      string `json:"protocol,omitempty"`       // protocol override
	Provider      string `json:"provider,omitempty"`       // provider name (display only)
	ContextLength int    `json:"context_length,omitempty"` // model context window; 0 inherits primary
}

// KnowledgeVisionLLMConfig is the configuration for the optional Vision LLM
// used by the knowledge base to generate high-quality image descriptions.
// Uses OpenAI-compatible /v1/chat/completions endpoint with image_url content blocks.
//
// Resolution priority:
//  1. Main LLM supports vision (SupportsVision=true) → auto-derive config, no separate setup needed
//  2. This config explicitly set + verified → use it
//  3. Neither available → fall back to OCR + context inference
type KnowledgeVisionLLMConfig struct {
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"base_url,omitempty"`
	APIKey      string `json:"api_key,omitempty"`
	Model       string `json:"model,omitempty"`
	MaxTokens   int    `json:"max_tokens,omitempty"`
	TimeoutSec  int    `json:"timeout_sec,omitempty"`
	Verified    bool   `json:"verified,omitempty"`
	FromMainLLM bool   `json:"from_main_llm,omitempty"` // true when auto-derived from main LLM
}

// NewKnowledgeVisionLLMConfigFromMainLLM creates a config derived from the main LLM
// when it supports vision. Auto-verified because the main LLM has already been tested.
func NewKnowledgeVisionLLMConfigFromMainLLM(url, key, model string) KnowledgeVisionLLMConfig {
	return KnowledgeVisionLLMConfig{
		Enabled:     true,
		BaseURL:     url,
		APIKey:      key,
		Model:       model,
		MaxTokens:   500,
		TimeoutSec:  30,
		Verified:    true,
		FromMainLLM: true,
	}
}

// IsConfigured returns true if the Vision LLM has enough configuration to attempt a call.
func (c KnowledgeVisionLLMConfig) IsConfigured() bool {
	return c.Enabled && c.BaseURL != "" && c.APIKey != "" && c.Model != ""
}

// SSHHostEntry describes a preconfigured SSH remote host.
type SSHHostEntry struct {
	Label      string `json:"label"`                 // Human-readable label, e.g. "prod-web-01"
	Host       string `json:"host"`                  // Hostname or IP address
	Port       int    `json:"port,omitempty"`        // Default 22
	User       string `json:"user"`                  // Login username
	AuthMethod string `json:"auth_method,omitempty"` // key/password/agent
	KeyPath    string `json:"key_path,omitempty"`    // Private key path
	// Password is optional in-memory secret for auth_method=password.
	// Prefer not persisting this to disk config; Hub mobile agent injects from vault.
	Password string `json:"password,omitempty"`
	// Passphrase unlocks KeyPath when the private key is encrypted.
	Passphrase string `json:"passphrase,omitempty"`
	// HostKeyFingerprint pins the SSH host key (for example SHA256:...).
	// Remote coding-runtime tasks require this immutable trust anchor; a
	// display label or DNS name alone is not enough to safely recover work.
	HostKeyFingerprint string `json:"host_key_fingerprint,omitempty"`
}

// IsWeixinLocalMode returns the effective WeChat local mode setting.
// When the field has never been explicitly set (nil):
//   - If Hub is activated (RemoteMachineID is set), default to Hub/remote mode (false)
//   - Otherwise, default to local mode (true)
func (c *AppConfig) IsWeixinLocalMode() bool {
	if c.WeixinLocalMode == nil {
		// Auto-detect: if Hub is activated, default to Hub mode
		if c.RemoteMachineID != "" {
			return false
		}
		return true
	}
	return *c.WeixinLocalMode
}

// SetWeixinLocal sets the WeixinLocalMode pointer field.
func (c *AppConfig) SetWeixinLocal(v bool) {
	c.WeixinLocalMode = &v
}

// IsQQBotLocalMode returns the effective QQ Bot local mode setting.
func (c *AppConfig) IsQQBotLocalMode() bool {
	if c.QQBotLocalMode == nil {
		if c.RemoteMachineID != "" {
			return false
		}
		return true
	}
	return *c.QQBotLocalMode
}

// SetQQBotLocal sets the QQBotLocalMode pointer field.
func (c *AppConfig) SetQQBotLocal(v bool) {
	c.QQBotLocalMode = &v
}

// IsTelegramLocalMode returns the effective Telegram local mode setting.
func (c *AppConfig) IsTelegramLocalMode() bool {
	if c.TelegramLocalMode == nil {
		if c.RemoteMachineID != "" {
			return false
		}
		return true
	}
	return *c.TelegramLocalMode
}

// SetTelegramLocal sets the TelegramLocalMode pointer field.
func (c *AppConfig) SetTelegramLocal(v bool) {
	c.TelegramLocalMode = &v
}

// ApplySharedAgentLoopMigration enables the shared agent loop once for
// existing installs that predate SharedAgentLoopEnabled.
//
// Behavior:
//   - If SharedAgentLoopMigrated is already true → no-op.
//   - Otherwise sets SharedAgentLoopEnabled=true and SharedAgentLoopMigrated=true.
//
// After migration, users who set SharedAgentLoopEnabled=false keep that choice
// because SharedAgentLoopMigrated remains true. Returns true when cfg changed.
func ApplySharedAgentLoopMigration(cfg *AppConfig) bool {
	if cfg == nil || cfg.SharedAgentLoopMigrated {
		return false
	}
	cfg.SharedAgentLoopEnabled = true
	cfg.SharedAgentLoopMigrated = true
	return true
}

// LansengerApiGatewayURL returns the effective API gateway URL.
// Falls back to the default Lansenger gateway if not configured.
func (c *AppConfig) LansengerApiGatewayURL() string {
	url := strings.TrimSpace(c.LansengerGatewayURL)
	if url != "" {
		return url
	}
	return "https://apigw.lx.qianxin.com"
}

// LansengerWebSocketGatewayURL returns the optional WebSocket gateway override.
func (c *AppConfig) LansengerWebSocketGatewayURL() string {
	return strings.TrimSpace(c.LansengerWSSURL)
}

// IsLansengerLocalMode returns the effective Lansenger local mode setting.
// Default is always true (local/单机) regardless of Hub registration status.
// Unlike other IM gateways, Lansenger defaults to local mode because Hub's
// multi-machine routing requires device selection which has poor UX in
// Lansenger (no interactive cards, text-only prompts).
func (c *AppConfig) IsLansengerLocalMode() bool {
	if c.LansengerLocalMode == nil {
		return true
	}
	return *c.LansengerLocalMode
}

// SetLansengerLocal sets the LansengerLocalMode pointer field.
func (c *AppConfig) SetLansengerLocal(v bool) {
	c.LansengerLocalMode = &v
}

// LansengerGroupFileLimit returns the attachment limit for a group. Zero is
// the explicit unlimited value and the default for groups without an entry.
func (c *AppConfig) LansengerGroupFileLimit(groupID string) int64 {
	if c == nil || strings.TrimSpace(groupID) == "" {
		return 0
	}
	limit := c.LansengerGroupFileMaxBytes[strings.TrimSpace(groupID)]
	if limit < 0 {
		return 0
	}
	return limit
}

// SetLansengerGroupFileLimit sets a per-group attachment limit. Zero removes
// the entry because unlimited is the default. It reports whether config changed.
func (c *AppConfig) SetLansengerGroupFileLimit(groupID string, maxBytes int64) bool {
	if c == nil {
		return false
	}
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	current := c.LansengerGroupFileLimit(groupID)
	if current == maxBytes {
		return false
	}
	if maxBytes == 0 {
		delete(c.LansengerGroupFileMaxBytes, groupID)
		if len(c.LansengerGroupFileMaxBytes) == 0 {
			c.LansengerGroupFileMaxBytes = nil
		}
		return true
	}
	if c.LansengerGroupFileMaxBytes == nil {
		c.LansengerGroupFileMaxBytes = make(map[string]int64)
	}
	c.LansengerGroupFileMaxBytes[groupID] = maxBytes
	return true
}

// IsLansengerGroupIgnored reports whether groupID is on the ignore list.
// Matching is case-sensitive after trim (Lansenger group IDs are opaque tokens).
func (c *AppConfig) IsLansengerGroupIgnored(groupID string) bool {
	if c == nil {
		return false
	}
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	for _, id := range c.LansengerIgnoredGroupIDs {
		if strings.TrimSpace(id) == groupID {
			return true
		}
	}
	return false
}

// IsLansengerRequireMention returns whether group messages must @ the bot.
// Default true when unset (OpenClaw / 蓝信文档 default).
func (c *AppConfig) IsLansengerRequireMention() bool {
	if c == nil || c.LansengerRequireMention == nil {
		return true
	}
	return *c.LansengerRequireMention
}

// EffectiveLansengerGroupPolicy returns open | allowlist | disabled.
func (c *AppConfig) EffectiveLansengerGroupPolicy() string {
	if c == nil {
		return "open"
	}
	switch strings.ToLower(strings.TrimSpace(c.LansengerGroupPolicy)) {
	case "allowlist", "allow", "whitelist":
		return "allowlist"
	case "disabled", "off", "none":
		return "disabled"
	default:
		return "open"
	}
}

// MaxLansengerIgnoredGroups caps how many groups can be locally silenced / allowlisted.
const MaxLansengerIgnoredGroups = 500

// MaxLansengerAllowedGroups caps the allowlist size (same order of magnitude as ignore).
const MaxLansengerAllowedGroups = MaxLansengerIgnoredGroups

// SetLansengerGroupIgnored adds or removes groupID from the ignore list.
// Returns true when the list changed.
func (c *AppConfig) SetLansengerGroupIgnored(groupID string, ignored bool) bool {
	if c == nil {
		return false
	}
	return setLansengerIDList(&c.LansengerIgnoredGroupIDs, groupID, ignored, MaxLansengerIgnoredGroups)
}

// IsLansengerGroupAllowed reports whether groupID is on the allowlist
// (used when group policy is allowlist).
func (c *AppConfig) IsLansengerGroupAllowed(groupID string) bool {
	if c == nil {
		return false
	}
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	for _, id := range c.LansengerAllowedGroupIDs {
		if strings.TrimSpace(id) == groupID {
			return true
		}
	}
	return false
}

// SetLansengerGroupAllowed adds or removes groupID from the allowlist.
// Returns true when the list changed.
func (c *AppConfig) SetLansengerGroupAllowed(groupID string, allowed bool) bool {
	if c == nil {
		return false
	}
	return setLansengerIDList(&c.LansengerAllowedGroupIDs, groupID, allowed, MaxLansengerAllowedGroups)
}

func setLansengerIDList(list *[]string, groupID string, present bool, maxN int) bool {
	if list == nil {
		return false
	}
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	if present {
		for _, id := range *list {
			if strings.TrimSpace(id) == groupID {
				return false
			}
		}
		cur := *list
		if maxN > 0 && len(cur) >= maxN {
			cur = append([]string(nil), cur[1:]...)
		}
		*list = append(append([]string(nil), cur...), groupID)
		return true
	}
	out := make([]string, 0, len(*list))
	changed := false
	for _, id := range *list {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if id == groupID {
			changed = true
			continue
		}
		out = append(out, id)
	}
	if !changed {
		return false
	}
	if len(out) == 0 {
		*list = nil
	} else {
		*list = out
	}
	return true
}

// IsThirdPartyGatewayLocalMode returns the effective third-party gateway local mode setting.
func (c *AppConfig) IsThirdPartyGatewayLocalMode() bool {
	if c.ThirdPartyGatewayLocalMode == nil {
		if c.RemoteMachineID != "" {
			return false
		}
		return true
	}
	return *c.ThirdPartyGatewayLocalMode
}

// SetThirdPartyGatewayLocal sets the ThirdPartyGatewayLocalMode pointer field.
func (c *AppConfig) SetThirdPartyGatewayLocal(v bool) {
	c.ThirdPartyGatewayLocalMode = &v
}

// IsCodingQualityGateEnabled always reports false: the post-run coding quality
// audit gate has been removed so completed tasks are not failed by heuristic
// audit checks. The JSON config field is retained for backwards compatibility.
func (c *AppConfig) IsCodingQualityGateEnabled() bool {
	return false
}

// SetCodingQualityGateEnabled sets the CodingQualityGateEnabled pointer field.
func (c *AppConfig) SetCodingQualityGateEnabled(v bool) {
	c.CodingQualityGateEnabled = &v
}

// IsCodingAdvisorEnabled reports whether coding turns may consult the
// review-slot advisor. The product default is on; an explicit false turns it
// off.
func (c *AppConfig) IsCodingAdvisorEnabled() bool {
	if c == nil || c.CodingAdvisorEnabled == nil {
		return true
	}
	return *c.CodingAdvisorEnabled
}

// SetCodingAdvisorEnabled sets the CodingAdvisorEnabled pointer field.
func (c *AppConfig) SetCodingAdvisorEnabled(v bool) {
	c.CodingAdvisorEnabled = &v
}

const (
	// CodingFinalReviewTriggerMultiFile triggers a final review for a finished
	// task that changed two or more files.
	CodingFinalReviewTriggerMultiFile = "multi_file"
	// CodingFinalReviewTriggerBugfix triggers a final review when the task title
	// or description names a bug fix.
	CodingFinalReviewTriggerBugfix = "bugfix"
	// CodingFinalReviewTriggerRequirementMulti triggers a final review when the
	// task description or acceptance criteria list two or more requirement items.
	CodingFinalReviewTriggerRequirementMulti = "requirement_multi"
	// CodingFinalReviewMaxPerTurnDefault is how many post-turn final reviews one
	// turn runs when the operator has not configured a limit.
	CodingFinalReviewMaxPerTurnDefault = 1
	// CodingFinalReviewMaxPerTurnLimit caps the configurable per-turn limit.
	CodingFinalReviewMaxPerTurnLimit = 10
)

// CodingFinalReviewValidTriggers returns the supported trigger ids in the
// canonical order they are stored and evaluated.
func CodingFinalReviewValidTriggers() []string {
	return []string{
		CodingFinalReviewTriggerMultiFile,
		CodingFinalReviewTriggerBugfix,
		CodingFinalReviewTriggerRequirementMulti,
	}
}

// DefaultCodingFinalReviewTriggers returns the default trigger list as it is
// stored in config.
func DefaultCodingFinalReviewTriggers() string {
	return strings.Join(CodingFinalReviewValidTriggers(), ",")
}

// NormalizeCodingFinalReviewTriggers parses a comma-separated trigger list,
// lowercases and de-duplicates it, and writes it in canonical order. Unknown
// ids and an empty list are rejected so a typo never silently turns review off.
func NormalizeCodingFinalReviewTriggers(raw string) (string, error) {
	valid := map[string]bool{}
	for _, id := range CodingFinalReviewValidTriggers() {
		valid[id] = true
	}
	seen := map[string]bool{}
	var unknown []string
	for _, part := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" {
			continue
		}
		if !valid[id] {
			unknown = append(unknown, id)
			continue
		}
		seen[id] = true
	}
	if len(unknown) > 0 {
		return "", fmt.Errorf("coding_final_review_triggers has unknown trigger(s): %s (valid: %s)", strings.Join(unknown, ", "), DefaultCodingFinalReviewTriggers())
	}
	var ordered []string
	for _, id := range CodingFinalReviewValidTriggers() {
		if seen[id] {
			ordered = append(ordered, id)
		}
	}
	if len(ordered) == 0 {
		return "", fmt.Errorf("coding_final_review_triggers must list at least one trigger (valid: %s)", DefaultCodingFinalReviewTriggers())
	}
	return strings.Join(ordered, ","), nil
}

// CodingFinalReviewTriggerList returns the effective trigger list. An unset or
// unreadable stored value falls back to the defaults instead of silently
// disabling review.
func (c *AppConfig) CodingFinalReviewTriggerList() []string {
	if c != nil && c.CodingFinalReviewTriggers != nil {
		if normalized, err := NormalizeCodingFinalReviewTriggers(*c.CodingFinalReviewTriggers); err == nil {
			return strings.Split(normalized, ",")
		}
	}
	return CodingFinalReviewValidTriggers()
}

// SetCodingFinalReviewTriggers sets the CodingFinalReviewTriggers pointer field.
func (c *AppConfig) SetCodingFinalReviewTriggers(v string) {
	c.CodingFinalReviewTriggers = &v
}

// CodingFinalReviewMaxPerTurnValue returns the effective per-turn cap: unset,
// zero or negative means the default 1, and values above the limit are capped.
func (c *AppConfig) CodingFinalReviewMaxPerTurnValue() int {
	if c == nil || c.CodingFinalReviewMaxPerTurn == nil {
		return CodingFinalReviewMaxPerTurnDefault
	}
	v := *c.CodingFinalReviewMaxPerTurn
	if v <= 0 {
		return CodingFinalReviewMaxPerTurnDefault
	}
	if v > CodingFinalReviewMaxPerTurnLimit {
		return CodingFinalReviewMaxPerTurnLimit
	}
	return v
}

// SetCodingFinalReviewMaxPerTurn sets the CodingFinalReviewMaxPerTurn pointer field.
func (c *AppConfig) SetCodingFinalReviewMaxPerTurn(v int) {
	c.CodingFinalReviewMaxPerTurn = &v
}

// IsCodingFinalReviewEnabled reports whether finished coding turns may run a
// host-triggered review on the review slot. The product default is on (nil->true);
// an explicit false disables it.
func (c *AppConfig) IsCodingFinalReviewEnabled() bool {
	if c == nil || c.CodingFinalReviewEnabled == nil {
		return true
	}
	return *c.CodingFinalReviewEnabled
}

// SetCodingFinalReviewEnabled sets the CodingFinalReviewEnabled pointer field.
func (c *AppConfig) SetCodingFinalReviewEnabled(v bool) {
	c.CodingFinalReviewEnabled = &v
}

// IsCodingPlanCoverageCheckEnabled reports whether plans run the pre-approval
// requirement coverage check. The product default is off (gray rollout).
func (c *AppConfig) IsCodingPlanCoverageCheckEnabled() bool {
	if c == nil || c.CodingPlanCoverageCheckEnabled == nil {
		return false
	}
	return *c.CodingPlanCoverageCheckEnabled
}

// SetCodingPlanCoverageCheckEnabled sets the CodingPlanCoverageCheckEnabled pointer field.
func (c *AppConfig) SetCodingPlanCoverageCheckEnabled(v bool) {
	c.CodingPlanCoverageCheckEnabled = &v
}

// IsAcpHostEnabled returns whether Mode B ACP host should run.
// Default is true when the field has never been set (nil).
func (c *AppConfig) IsAcpHostEnabled() bool {
	if c == nil || c.AcpHostEnabled == nil {
		return true
	}
	return *c.AcpHostEnabled
}

// SetAcpHostEnabled sets the AcpHostEnabled pointer field.
func (c *AppConfig) SetAcpHostEnabled(v bool) {
	c.AcpHostEnabled = &v
}

// IsAcpHostMirrorUI returns whether Mode B should mirror streams to the GUI AI chat.
// Default is true when nil.
func (c *AppConfig) IsAcpHostMirrorUI() bool {
	if c == nil || c.AcpHostMirrorUI == nil {
		return true
	}
	return *c.AcpHostMirrorUI
}

// SetAcpHostMirrorUI sets the AcpHostMirrorUI pointer field.
func (c *AppConfig) SetAcpHostMirrorUI(v bool) {
	c.AcpHostMirrorUI = &v
}

// IsAcpClientEnabled reports whether MaClaw may call an external ACP agent.
// Default is off: calling an external agent is an explicit operator choice.
func (c *AppConfig) IsAcpClientEnabled() bool {
	if c == nil || c.AcpClientEnabled == nil {
		return false
	}
	return *c.AcpClientEnabled
}

// SetAcpClientEnabled sets the AcpClientEnabled pointer field.
func (c *AppConfig) SetAcpClientEnabled(v bool) {
	c.AcpClientEnabled = &v
}

// AcpAgentTransportKind returns the configured ACP transport: "stdio",
// "tcp" or "localrelay". Empty defaults to "stdio". The local-relay
// spellings are aliases of "localrelay": the cloud bot reaches the local
// ACP host on the person's computer through the local bridge.
func (c *AppConfig) AcpAgentTransportKind() string {
	if c == nil {
		return "stdio"
	}
	switch strings.ToLower(strings.TrimSpace(c.AcpAgentTransport)) {
	case "tcp":
		return "tcp"
	case "localrelay", "local-relay", "local_relay", "relay", "bridge", "localbridge", "local_bridge":
		return "localrelay"
	default:
		return "stdio"
	}
}

// IsAcpAgentAutoApprove reports whether agent permission requests are
// answered with allow_once.
func (c *AppConfig) IsAcpAgentAutoApprove() bool {
	if c == nil || c.AcpAgentAutoApprove == nil {
		return true
	}
	return *c.AcpAgentAutoApprove
}

// SetAcpAgentAutoApprove sets the AcpAgentAutoApprove pointer field.
func (c *AppConfig) SetAcpAgentAutoApprove(v bool) {
	c.AcpAgentAutoApprove = &v
}

// AcpAgentConfigured reports whether an external ACP agent is reachable by
// configuration.
func (c *AppConfig) AcpAgentConfigured() bool {
	if c == nil {
		return false
	}
	switch c.AcpAgentTransportKind() {
	case "tcp":
		return c.AcpAgentPort > 0
	case "localrelay":
		// The local ACP host lives on the person's computer and the local
		// bridge provides the endpoint, so choosing this transport is enough.
		return true
	}
	return strings.TrimSpace(c.AcpAgentCommand) != ""
}

// AcpAgentEnvMap parses the configured environment of the external ACP
// agent.
//
// Two shapes are accepted: a JSON object and KEY=VALUE lines. The JSON
// object wins when it parses, so a value that contains "=" survives.
func (c *AppConfig) AcpAgentEnvMap() map[string]string {
	if c == nil {
		return nil
	}
	trimmed := strings.TrimSpace(c.AcpAgentEnv)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var object map[string]string
		if err := json.Unmarshal([]byte(trimmed), &object); err == nil {
			env := map[string]string{}
			for key, value := range object {
				key = strings.TrimSpace(key)
				if key == "" {
					continue
				}
				env[key] = value
			}
			if len(env) == 0 {
				return nil
			}
			return env
		}
	}
	env := map[string]string{}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		env[key] = strings.TrimSpace(value)
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// AcpAgentAuthParamsMap parses the authenticate request params override.
//
// An invalid JSON object is ignored: the default params still work for the
// agents that take the method id and the credential.
func (c *AppConfig) AcpAgentAuthParamsMap() map[string]any {
	if c == nil {
		return nil
	}
	trimmed := strings.TrimSpace(c.AcpAgentAuthParams)
	if trimmed == "" {
		return nil
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(trimmed), &object); err != nil {
		return nil
	}
	if len(object) == 0 {
		return nil
	}
	return object
}

// PreferredAcpHostPort returns the configured preferred port (0 = ephemeral).
func (c *AppConfig) PreferredAcpHostPort() int {
	if c == nil {
		return 0
	}
	if c.AcpHostPort < 0 || c.AcpHostPort > 65535 {
		return 0
	}
	return c.AcpHostPort
}

// IsMcpHostEnabled reports whether the inbound MCP server should listen.
// Unlike ACP, nil means off: the server stays down until the user turns it on.
func (c *AppConfig) IsMcpHostEnabled() bool {
	if c == nil || c.McpHostEnabled == nil {
		return false
	}
	return *c.McpHostEnabled
}

// SetMcpHostEnabled sets the McpHostEnabled pointer field.
func (c *AppConfig) SetMcpHostEnabled(v bool) {
	c.McpHostEnabled = &v
}

// IsMcpHostLanEnabled reports whether the MCP host may bind a non-loopback
// (wildcard) listener so LAN clients can connect. Nil means off.
func (c *AppConfig) IsMcpHostLanEnabled() bool {
	if c == nil || c.McpHostLanEnabled == nil {
		return false
	}
	return *c.McpHostLanEnabled
}

// SetMcpHostLanEnabled sets the McpHostLanEnabled pointer field.
func (c *AppConfig) SetMcpHostLanEnabled(v bool) {
	c.McpHostLanEnabled = &v
}

// PreferredMcpHostPort returns the configured MCP port.
// 0 means try 18790 and then an ephemeral port.
func (c *AppConfig) PreferredMcpHostPort() int {
	if c == nil || c.McpHostPort < 0 || c.McpHostPort > 65535 {
		return 0
	}
	return c.McpHostPort
}

// HubCenterBaseURLs returns HubCenter seed URLs using the unique enrollment
// algorithm (must stay aligned with remote.EffectiveHubCenterSeeds):
//
//  1. Public enrollment identity first (preferred + customs; non-preferred
//     official defaults like hubs2 are stripped — they are discovery seeds only).
//  2. Official defaults only when no public registration exists.
//  3. Never merge defaults over an enrolled public center.
//
// defaultHubCenterURL is kept for API compatibility; folded into defaults.
// URLs are normalized the same way as remote.NormalizeHubCenterURL (scheme + trim).
func (c *AppConfig) HubCenterBaseURLs(defaultHubCenterURL string, defaultHubCenterURLs []string) []string {
	if c == nil {
		return nil
	}
	pref := normalizeHubCenterConfigURL(c.RemoteHubCenterURL)
	// Public enrollment only when preferred itself is public (matches
	// remote.RegisteredPublicHubCenterURLs). Loopback preferred must not promote
	// leftover public defaults from remote_hubcenter_urls into the seed list.
	if pref != "" && !isConfiguredHubCenterLoopbackURL(pref) {
		public := make([]string, 0, 1+len(c.RemoteHubCenterURLs))
		seen := make(map[string]struct{}, 1+len(c.RemoteHubCenterURLs))
		add := func(value string) {
			value = normalizeHubCenterConfigURL(value)
			if value == "" || isConfiguredHubCenterLoopbackURL(value) {
				return
			}
			if _, ok := seen[value]; ok {
				return
			}
			seen[value] = struct{}{}
			public = append(public, value)
		}
		add(c.RemoteHubCenterURL)
		for _, value := range c.RemoteHubCenterURLs {
			add(value)
		}
		if len(public) == 0 {
			return []string{pref}
		}
		return filterAppConfigEnrollmentPublicURLs(pref, public, defaultHubCenterURL, defaultHubCenterURLs)
	}
	// Unregistered / local-dev: loopbacks only + official defaults for discovery.
	// Do not re-seed leftover public URLs from remote_hubcenter_urls (pollution).
	out := make([]string, 0, 1+len(c.RemoteHubCenterURLs)+len(defaultHubCenterURLs)+1)
	seen := make(map[string]struct{}, cap(out))
	addOut := func(value string) {
		value = normalizeHubCenterConfigURL(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	addLoopback := func(value string) {
		value = normalizeHubCenterConfigURL(value)
		if value == "" || !isConfiguredHubCenterLoopbackURL(value) {
			return
		}
		addOut(value)
	}
	addLoopback(c.RemoteHubCenterURL)
	for _, value := range c.RemoteHubCenterURLs {
		addLoopback(value)
	}
	addOut(defaultHubCenterURL)
	for _, value := range defaultHubCenterURLs {
		addOut(value)
	}
	return out
}

// ConfiguredHubCenterBaseURL returns the public enrollment HubCenter URL
// (About identity). Empty when preferred is unset/loopback or no public center
// is configured. Non-preferred official defaults in remote_hubcenter_urls are
// ignored; loopback preferred never promotes leftover public defaults.
func (c *AppConfig) ConfiguredHubCenterBaseURL() string {
	if c == nil {
		return ""
	}
	pref := normalizeHubCenterConfigURL(c.RemoteHubCenterURL)
	if pref == "" || isConfiguredHubCenterLoopbackURL(pref) {
		return ""
	}
	public := make([]string, 0, 1+len(c.RemoteHubCenterURLs))
	for _, value := range append([]string{c.RemoteHubCenterURL}, c.RemoteHubCenterURLs...) {
		value = normalizeHubCenterConfigURL(value)
		if value != "" && !isConfiguredHubCenterLoopbackURL(value) {
			public = append(public, value)
		}
	}
	if len(public) == 0 {
		return pref
	}
	filtered := filterAppConfigEnrollmentPublicURLs(pref, public, "", nil)
	if len(filtered) == 0 {
		return pref
	}
	return filtered[0]
}

// filterAppConfigEnrollmentPublicURLs mirrors remote.filterEnrollmentPublicURLs
// without importing remote (import cycle). Non-preferred official defaults are
// dropped so polluted remote_hubcenter_urls cannot re-introduce hubs2.
func filterAppConfigEnrollmentPublicURLs(preferred string, public []string, defaultURL string, defaultURLs []string) []string {
	pref := normalizeHubCenterConfigURL(preferred)
	if pref == "" || isConfiguredHubCenterLoopbackURL(pref) {
		if len(public) > 0 {
			pref = public[0]
		}
	}
	defaultSet := make(map[string]struct{}, 1+len(defaultURLs)+3)
	// Always include known built-in defaults when not provided (keep in sync with
	// remote.DefaultRemoteHubCenterURLs for pollution filtering).
	for _, u := range []string{
		"https://hubs.mypapers.top",
		"https://hubs.maclaw.top",
		"https://hubs2.maclaw.top",
	} {
		defaultSet[u] = struct{}{}
	}
	if v := normalizeHubCenterConfigURL(defaultURL); v != "" {
		defaultSet[v] = struct{}{}
	}
	for _, u := range defaultURLs {
		if v := normalizeHubCenterConfigURL(u); v != "" {
			defaultSet[v] = struct{}{}
		}
	}
	out := make([]string, 0, len(public))
	seen := make(map[string]struct{}, len(public))
	add := func(u string) {
		u = normalizeHubCenterConfigURL(u)
		if u == "" {
			return
		}
		if _, ok := seen[u]; ok {
			return
		}
		if _, isDefault := defaultSet[u]; isDefault && u != pref {
			return
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	if pref != "" && !isConfiguredHubCenterLoopbackURL(pref) {
		add(pref)
	}
	for _, u := range public {
		add(u)
	}
	return out
}

// normalizeHubCenterConfigURL mirrors remote.NormalizeHubCenterURL without
// importing remote (import cycle). Keep behavior in lockstep with that helper.
func normalizeHubCenterConfigURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	return strings.TrimRight(value, "/")
}

func (c *AppConfig) SkillHubBaseURL(defaultHubCenterURL string) string {
	return c.ConfiguredHubCenterBaseURL()
}

// SkillMarketBaseURL returns the base URL for SkillMarket APIs (/api/v1/skillmarket/*).
// SkillMarket is hosted on the same HubCenter server as SkillHub.
func (c *AppConfig) SkillMarketBaseURL(defaultHubCenterURL string) string {
	return c.SkillHubBaseURL(defaultHubCenterURL)
}

func isConfiguredHubCenterLoopbackURL(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if ip := net.ParseIP(strings.Trim(value, "[]")); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	parseValue := value
	if !strings.Contains(parseValue, "://") {
		parseValue = "https://" + parseValue
	}
	host := ""
	if parsed, err := url.Parse(parseValue); err == nil {
		host = strings.TrimSpace(parsed.Hostname())
	}
	if host == "" {
		host = strings.TrimSpace(value)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}
