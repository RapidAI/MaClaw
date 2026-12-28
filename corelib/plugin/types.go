package plugin

import "context"

// PluginType 标识插件的底层实现类型。
type PluginType string

const (
	PluginTypeMCP      PluginType = "mcp"       // 远程 MCP Server
	PluginTypeLocalMCP PluginType = "local_mcp" // 本地 stdio MCP Server
	PluginTypeNLSkill  PluginType = "nlskill"   // NL 技能
	PluginTypeNative   PluginType = "native"    // 原生 Go 插件（编译进仓库的 EntryPointProvider）
	PluginTypeScript   PluginType = "script"    // 脚本工具（shell/python 等，无需 MCP 协议）
	PluginTypeGoModule PluginType = "go_module" // 安装时编译的 sidecar。不是 plugin.Open。
)

// PluginScope 标识插件的发现来源。
type PluginScope string

const (
	ScopeUser    PluginScope = "user"    // ~/.maclaw/plugins/
	ScopeProject PluginScope = "project" // .maclaw/plugins/
	ScopePackage PluginScope = "package" // Go entry points
	ScopeBuiltin PluginScope = "builtin" // 内置
)

// PluginManifest 描述插件的静态元数据。
type PluginManifest struct {
	Name        string      `yaml:"name" json:"name"`
	Version     string      `yaml:"version" json:"version"`
	Description string      `yaml:"description" json:"description"`
	Type        PluginType  `yaml:"type" json:"type"`
	Scope       PluginScope `json:"scope"`
	Author      string      `yaml:"author" json:"author"`
	Tags        []string    `yaml:"tags" json:"tags"`
	Platforms   []string    `yaml:"platforms" json:"platforms"` // 空=全平台
	Dir         string      `json:"dir"`                        // 插件目录绝对路径

	// RawTypeConfig 存储 mcp/local_mcp/nlskill 类型的特有配置段。
	RawTypeConfig map[string]interface{} `yaml:"-" json:"-"`

	// Settings 存储 plugin.yaml 中的自定义设置。
	Settings map[string]interface{} `yaml:"settings,omitempty" json:"settings,omitempty"`

	// 以下字段只对 type: go_module 有意义。其他类型保持零值。
	ManifestVersion int                  `yaml:"manifest_version,omitempty" json:"manifest_version,omitempty"`
	SDKAPI          string               `yaml:"sdk_api,omitempty" json:"sdk_api,omitempty"`
	MinHostBuild    int                  `yaml:"min_host_build,omitempty" json:"min_host_build,omitempty"`
	Permissions     []string             `yaml:"permissions,omitempty" json:"permissions,omitempty"`
	SettingsSchema  []SettingSchemaField `yaml:"settings_schema,omitempty" json:"settings_schema,omitempty"`
	UI              *PluginUI            `yaml:"ui,omitempty" json:"ui,omitempty"`
	GoModule        *GoModuleSpec        `yaml:"-" json:"-"`
}

// PluginUI 是可选预览页。Enabled 为假时预览区不加模式。
type PluginUI struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Title   string `yaml:"title,omitempty" json:"title,omitempty"`
}

// GoModuleSpec 是 plugin.yaml 的 go_module 段。
type GoModuleSpec struct {
	Module         string   `yaml:"module" json:"module"`
	Entry          string   `yaml:"entry" json:"entry"`
	Go             string   `yaml:"go" json:"go"`
	ToolTimeoutSec int      `yaml:"tool_timeout_sec" json:"tool_timeout_sec"`
	Hooks          []string `yaml:"hooks" json:"hooks"`
}

// PluginConfig 是传递给 Plugin.Init() 的运行时配置。
type PluginConfig struct {
	// DataDir 是插件可以存储持久化数据的目录。
	DataDir string

	// Settings 是从 plugin.yaml 的 settings 字段解析的自定义配置。
	Settings map[string]interface{}

	// Logger 是插件可以使用的日志接口。
	Logger PluginLogger
}

// PluginLogger 是插件使用的日志接口。
type PluginLogger interface {
	Info(msg string, args ...interface{})
	Warn(msg string, args ...interface{})
	Error(msg string, args ...interface{})
}

// ToolDefinition 描述插件提供的一个工具。
type ToolDefinition struct {
	Name        string                                            `json:"name"`
	Description string                                            `json:"description"`
	InputSchema map[string]interface{}                            `json:"input_schema"`
	Required    []string                                          `json:"required"`
	Tags        []string                                          `json:"tags"`
	Handler     func(args map[string]interface{}) (string, error) `json:"-"`
}

// HookDefinition 描述插件提供的一个 hook。
type HookDefinition struct {
	Name    string                                               `json:"name"`
	Event   string                                               `json:"event"` // "pre_tool_call", "post_tool_call", "on_message", etc.
	Handler func(ctx context.Context, payload interface{}) error `json:"-"`
}

// CLICommand 描述插件提供的一个 CLI 子命令。
type CLICommand struct {
	Name        string                    `json:"name"`
	Description string                    `json:"description"`
	Run         func(args []string) error `json:"-"`
}

// HealthStatus 描述插件的健康状态。
type HealthStatus struct {
	Status  PluginHealthStatus `json:"status"` // "healthy", "degraded", "unhealthy"
	Message string             `json:"message,omitempty"`
}

// PluginInfo 是面向用户的插件信息视图。
type PluginInfo struct {
	Name        string       `json:"name"`
	Version     string       `json:"version"`
	Description string       `json:"description"`
	Type        PluginType   `json:"type"`
	Scope       PluginScope  `json:"scope"`
	Status      PluginStatus `json:"status"`
	ToolCount   int          `json:"tool_count"`
	HookCount   int          `json:"hook_count"`
	Health      HealthStatus `json:"health"`
	Error       string       `json:"error,omitempty"`
}
