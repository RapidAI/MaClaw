package mcp

import "strings"

// ManageMCPAction describes a single action supported by the manage_mcp tool.
type ManageMCPAction struct {
	// Name is the action identifier used in the "action" parameter (e.g. "list", "add").
	Name string
	// Brief is a short one-line description used in tool definitions sent to the LLM.
	Brief string
}

// ManageMCPActions is the single source of truth for all actions supported by
// the manage_mcp tool. Tool definitions, error messages, and tests MUST derive
// their action lists from this slice.
//
// To add a new action:
//  1. Append an entry here.
//  2. Add the handler case in guiapp/im_tool_manage_mcp.go toolManageMCP().
//  3. Done. Descriptions, error messages, and tests auto-update.
//
// enable/disable/set_autostart only apply to local stdio servers: the remote
// MCPServerEntry has no Disabled/AutoStart field — its lifecycle boundary is
// remove (re-add with new settings instead).
var ManageMCPActions = []ManageMCPAction{
	{"list", "列出已注册的 MCP Server（远端 HTTP 与本地 stdio，一行一个，含运行状态、健康度与 runtime 同步状态）"},
	{"add", "新增 MCP Server：远端传 name + url（可选 auth_type=none|api_key|bearer、auth_secret、headers）；本地 stdio 传 name + command（可选 args、env、working_dir）。新条目不会自动启动，注册后自动探测工具"},
	{"remove", "移除指定的 MCP Server（server_id 支持 ID 或 Name；企业强制下发的条目不可删，本地条目会同时停掉运行中的进程）"},
	{"enable", "启用一个已禁用的本地 stdio MCP Server（name 或 server_id 必填；清除 disabled 标志并立即拉起进程）"},
	{"disable", "禁用一个本地 stdio MCP Server（name 或 server_id 必填；停掉运行中的进程，配置保留，之后可用 enable 恢复）"},
	{"set_autostart", "设置本地 stdio MCP Server 是否随应用自启（server_id + enabled 必填；enabled=true 时立即拉起）"},
	{"health_check", "对指定的 MCP Server 做一次健康检查（server_id 支持 ID 或 Name）"},
	{"tools", "列出指定 MCP Server 当前暴露的工具（server_id 支持 ID 或 Name）"},
}

// ManageMCPActionNames returns the ordered list of action name strings.
func ManageMCPActionNames() []string {
	names := make([]string, len(ManageMCPActions))
	for i, a := range ManageMCPActions {
		names[i] = a.Name
	}
	return names
}

// ManageMCPActionSlash returns action names joined by "/" (e.g. "list/add/...").
func ManageMCPActionSlash() string {
	return strings.Join(ManageMCPActionNames(), "/")
}

// ManageMCPDescription builds the full tool description from the action list.
func ManageMCPDescription() string {
	var b strings.Builder
	b.WriteString("MCP Server 管理（action: ")
	b.WriteString(ManageMCPActionSlash())
	b.WriteString("）。")
	for i, a := range ManageMCPActions {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(a.Name)
		b.WriteString(" ")
		b.WriteString(a.Brief)
	}
	b.WriteString("。批量 JSON 导入请改用 import_mcp_servers。不要直接读写 config.db 或 ~/.maclaw/mcp/ 下的文件来改 MCP 配置。")
	return b.String()
}

// ManageMCPUnknownActionError returns the standard error message for an unrecognized action.
func ManageMCPUnknownActionError(action string) string {
	return "未知 manage_mcp action: " + action + "（支持: " + ManageMCPActionSlash() + "）"
}

// ManageMCPActionIsValid returns true if the given action name is in the canonical list.
func ManageMCPActionIsValid(action string) bool {
	for _, a := range ManageMCPActions {
		if a.Name == action {
			return true
		}
	}
	return false
}

// NormalizeManageMCPAction maps common LLM/user aliases to the canonical
// manage_mcp action identifiers. Unknown actions are returned trimmed and
// lower-cased so callers can still report the original unsupported intent.
func NormalizeManageMCPAction(action string) string {
	normalized := strings.ToLower(strings.TrimSpace(action))
	switch normalized {
	case "ls", "servers", "status", "状态", "列表":
		return "list"
	case "create", "new", "register", "install", "install_local", "添加", "新增", "安装":
		return "add"
	case "delete", "del", "uninstall", "unregister", "rm", "删除", "卸载", "移除":
		return "remove"
	case "start", "unblock", "启用", "开启":
		return "enable"
	case "stop", "block", "禁用", "停用":
		return "disable"
	case "auto_start", "autostart", "set_auto_start", "自启":
		return "set_autostart"
	case "check", "health", "healthcheck", "ping", "健康检查":
		return "health_check"
	case "list_tools", "server_tools", "工具":
		return "tools"
	default:
		return normalized
	}
}
