package guiapp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
)

// 配置字段的通用写入能力来自 corelib/config 的反射 Schema，而不是在
// PatchConfigFields 里手写第二份白名单：
//
//   - 字段存在、可写（schema.Mutable），就不在下面的保护名单里；
//   - 能按字段类型把 JSON 值解码进 AppConfig 的对应字段；
//   - 不在 Schema 里、或者被保护的字段一律拒绝，错误文案与原来一致。
//
// 显式 switch 里已有的字段仍然先命中显式分支（那里有各自的校验和副作用），
// 通用分支只接那些「Schema 里有、switch 里没有」的简单设置 —— 加了新字段
// 之后布宝和设置面不会再因为漏写一个 case 而改不了它。
var schemaConfigFieldPatchDenied = map[string]bool{
	// 旧版迁移来源：只允许迁移逻辑读，不能由配置补丁直接覆盖。
	"answer_cache": true,
	// 数据目录要走 SetDataDir / 数据目录迁移，不能只改一个字符串。
	"data_dir": true,
	// 一次性迁移标记：由迁移代码自己维护。
	"office_read_scope_migrated":     true,
	"shared_agent_loop_migrated":     true,
	"pet_variant_migrated":           true,
	"pet_figurative_upgrade_pending": true,
	// 机器身份/注册信息：由登录与注册流程写入，不能当普通设置改。
	"remote_machine_id":    true,
	"remote_machine_token": true,
	"remote_sn":            true,
	"remote_user_id":       true,
	"remote_client_id":     true,
	// 运行时缓存/统计：不是设置。
	"nl_skills":       true,
	"llm_token_usage": true,
}

// Schema 字段表只反射一次：判断可写性/是否密钥会被脱敏、字段表、写入口
// 反复调用，不能每次都现反射整份 AppConfig。
var (
	bubaoConfigSchemaOnce sync.Once
	bubaoConfigSchemaMeta map[string]coreconfig.AppConfigFieldMetadata
)

func bubaoConfigSchemaFieldMap() map[string]coreconfig.AppConfigFieldMetadata {
	bubaoConfigSchemaOnce.Do(func() {
		bubaoConfigSchemaMeta = coreconfig.AppConfigFieldMap()
	})
	return bubaoConfigSchemaMeta
}

// schemaConfigStructuredSwitchKeys 是「结构化（数组/对象）但 PatchConfigFields
// 有显式分支」的字段清单：它们的校验、归一化和副作用都在显式 switch 里，
// 通用分支永远轮不到它们，但 Schema 仍要把 patchable 标成 true。
//
// 没登记在这里的结构化字段一律不走通用写入（fail closed）：配置里的大块
// 结构（数据库/邮箱/模型供应商/SSH/MCP/技能源等）都有专门的保存入口或校验，
// 让模型直接塞一整块 JSON 会绕过它们；新加的复杂字段要走专用 API 或补一个
// 显式 case 再登记到这里。
var schemaConfigStructuredSwitchKeys = map[string]bool{
	"claude": true, "codex": true, "opencode": true, "codebuddy": true, "iflow": true, "kilo": true,
	"projects":                               true,
	"llm_prompt_cache":                       true,
	"tool_cache_maintenance":                 true,
	"system_cleanup":                         true,
	"network_allowlist":                      true,
	"computer_use_target_apps":               true,
	"computer_use_approved_apps":             true,
	"semantic_tool_scope_routing":            true,
	"skill_sources_allowed":                  true,
	"trusted_skill_package_key_fingerprints": true,
	"messenger_allow_from":                   true,
	"lansenger_ignored_group_ids":            true,
	"lansenger_allowed_group_ids":            true,
	"lansenger_group_knowledge_source_ids":   true,
	"lansenger_group_allowed_directories":    true,
	"hardware_device_aliases":                true,
	"office_read_formats":                    true,
	"bubao_model_pairing":                    true,
	"bubao_patrol_config":                    true,
	"cloud_agent_model_pins":                 true,
	"model_routes":                           true,
	"favorite_employees":                     true,
	"favorite_employee_names":                true,
}

// bubaoConfigFieldPatchable 报告某个 AppConfig 字段能不能由通用补丁写入。
func bubaoConfigFieldPatchable(key string) bool {
	if key == "" || schemaConfigFieldPatchDenied[key] {
		return false
	}
	meta, ok := bubaoConfigSchemaFieldMap()[key]
	if !ok || !meta.Mutable {
		return false
	}
	if meta.Type == "object" || meta.Type == "array" {
		return schemaConfigStructuredSwitchKeys[key]
	}
	return true
}

// bubaoConfigSecretKey 报告某个配置键是不是密钥类：改它要过确认门。
//
// 除了 Schema 与核心规则（key/secret/token/password/credential），这里补上
// 几类「名字看不出、值却是凭据」的字段：外部 ACP Agent 的环境变量与认证参数
// 可以整段塞进 API Key；嵌套 headers/cookie 里的 Authorization 同理。
func bubaoConfigSecretKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "acp_agent_env", "acp_agent_auth_params", "authorization", "proxy-authorization", "cookie", "cookies":
		return true
	}
	if meta, ok := bubaoConfigSchemaFieldMap()[key]; ok && meta.Secret {
		return true
	}
	if coreconfig.ConfigKeyLooksSecret(key) {
		return true
	}
	for _, marker := range []string{"authorization", "cookie", "passwd"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// applySchemaConfigField 按 Schema 把 patch 里的一个字段写进 cfg。
//
// 这是 PatchConfigFields 默认分支的落点：不认识的键和受保护的键继续报
// 「unsupported config patch field」，已知字段按它自己的类型解码，类型
// 对不上时同样说清楚。
func applySchemaConfigField(cfg *corelib.AppConfig, key string, value interface{}) error {
	if cfg == nil || !bubaoConfigFieldPatchable(key) {
		return fmt.Errorf("unsupported config patch field: %s", key)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("config field %q cannot be encoded: %w", key, err)
	}
	rv := reflect.ValueOf(cfg).Elem()
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if schemaConfigJSONFieldName(field) != key {
			continue
		}
		dst := rv.Field(i)
		if !dst.CanSet() {
			return fmt.Errorf("config field %q is read-only", key)
		}
		next := reflect.New(field.Type)
		if err := json.Unmarshal(data, next.Interface()); err != nil {
			return fmt.Errorf("config field %q has invalid value: %w", key, err)
		}
		dst.Set(next.Elem())
		return nil
	}
	return fmt.Errorf("unsupported config patch field: %s", key)
}

func schemaConfigJSONFieldName(field reflect.StructField) string {
	if field.PkgPath != "" {
		return ""
	}
	tag := field.Tag.Get("json")
	if tag == "-" {
		return ""
	}
	name := strings.Split(tag, ",")[0]
	if name != "" {
		return name
	}
	return field.Name
}
