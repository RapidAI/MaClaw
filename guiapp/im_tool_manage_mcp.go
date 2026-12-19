package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	corelib "github.com/RapidAI/CodeClaw/corelib"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// manage_mcp is the model-facing MCP management gateway. Every mutating action
// delegates to the same App bindings the settings UI uses (RegisterMCPServer /
// RegisterLocalMCPServer / UpdateLocalMCPServer / Unregister* /
// SetLocalMCPAutoStart), so policy validation, workflow gates, hub security
// policy and runtime reconciliation cannot be bypassed. Config writes stay on
// the transactional config-store path; direct config.db / ~/.maclaw/mcp file
// edits are not part of any action.
type manageMCPAction string

const (
	manageMCPActionUnknown      manageMCPAction = ""
	manageMCPActionList         manageMCPAction = "list"
	manageMCPActionAdd          manageMCPAction = "add"
	manageMCPActionRemove       manageMCPAction = "remove"
	manageMCPActionEnable       manageMCPAction = "enable"
	manageMCPActionDisable      manageMCPAction = "disable"
	manageMCPActionSetAutoStart manageMCPAction = "set_autostart"
	manageMCPActionHealthCheck  manageMCPAction = "health_check"
	manageMCPActionTools        manageMCPAction = "tools"
)

func classifyManageMCPAction(action string) manageMCPAction {
	switch manageMCPAction(mcputil.NormalizeManageMCPAction(action)) {
	case manageMCPActionList:
		return manageMCPActionList
	case manageMCPActionAdd:
		return manageMCPActionAdd
	case manageMCPActionRemove:
		return manageMCPActionRemove
	case manageMCPActionEnable:
		return manageMCPActionEnable
	case manageMCPActionDisable:
		return manageMCPActionDisable
	case manageMCPActionSetAutoStart:
		return manageMCPActionSetAutoStart
	case manageMCPActionHealthCheck:
		return manageMCPActionHealthCheck
	case manageMCPActionTools:
		return manageMCPActionTools
	default:
		return manageMCPAction(strings.TrimSpace(action))
	}
}

// toolManageMCP dispatches the manage_mcp tool to individual handlers.
func (h *IMMessageHandler) toolManageMCP(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
	ownerID, explicitRuntimeOwner := runtimePolicyOwnerIDFromToolArgsWithPresence(args)
	if explicitRuntimeOwner && ownerID == "" {
		return "manage_mcp failed: runtime owner is missing; isolated runtime will not fall back to desktop owner"
	}
	action := stringVal(args, "action")
	switch classifyManageMCPAction(action) {
	case manageMCPActionList:
		return h.toolManageMCPList()
	case manageMCPActionAdd:
		return h.toolManageMCPAdd(args)
	case manageMCPActionRemove:
		return h.toolManageMCPRemove(args)
	case manageMCPActionEnable:
		return h.toolManageMCPSetDisabled(args, false)
	case manageMCPActionDisable:
		return h.toolManageMCPSetDisabled(args, true)
	case manageMCPActionSetAutoStart:
		return h.toolManageMCPSetAutoStart(args)
	case manageMCPActionHealthCheck:
		return h.toolManageMCPHealthCheck(args)
	case manageMCPActionTools:
		return h.toolManageMCPTools(args)
	default:
		return mcputil.ManageMCPUnknownActionError(action)
	}
}

// manageMCPResolve resolves a server reference (ID or Name) to its canonical
// ID plus the kind. Every server-targeting action funnels through here so
// Name aliases resolve the same way as in call_mcp_tool / list_mcp_tools.
func (h *IMMessageHandler) manageMCPResolve(args map[string]interface{}) (string, bool, string) {
	ref := strings.TrimSpace(stringVal(args, "server_id"))
	if ref == "" {
		// enable/disable accept "name" as the parameter name in the action brief.
		ref = strings.TrimSpace(stringVal(args, "name"))
	}
	if ref == "" {
		return "", false, "缺少 server_id 参数（支持 ID 或 Name，可先用 action=\"list\" 查看）"
	}
	if h == nil || h.app == nil {
		return "", false, "manage_mcp failed: app not initialized"
	}
	id, isLocal, err := h.resolveMCPServerRef(ref)
	if err == nil {
		return id, isLocal, ""
	}
	if strings.Contains(err.Error(), "ambiguous") {
		return "", false, fmt.Sprintf("解析 MCP Server %q 失败: %s", ref, err.Error())
	}
	// The shared resolver only knows running local clients and remote
	// entries — a DISABLED local server is invisible to it, and enable is
	// exactly the action that must reach one. Fall back to the full local
	// registry with the same ambiguity discipline.
	if h.app.mcpRegistry != nil {
		configured := h.app.mcpRegistry.ListLocalServers()
		for _, entry := range configured {
			if entry.ID == ref {
				return entry.ID, true, ""
			}
		}
		matches := make([]string, 0, 1)
		for _, entry := range configured {
			if strings.TrimSpace(entry.Name) == ref {
				matches = append(matches, entry.ID)
			}
		}
		switch {
		case len(matches) == 1:
			return matches[0], true, ""
		case len(matches) > 1:
			return "", false, fmt.Sprintf("解析 MCP Server %q 失败: 本地有 %d 个同名条目（%s），请传 id", ref, len(matches), strings.Join(matches, ", "))
		}
	}
	return "", false, fmt.Sprintf("解析 MCP Server %q 失败: %s", ref, err.Error())
}

func (h *IMMessageHandler) toolManageMCPList() string {
	if h == nil || h.app == nil {
		return "manage_mcp failed: app not initialized"
	}
	var b strings.Builder
	remotes := h.app.ListMCPServers()
	b.WriteString(fmt.Sprintf("远端 HTTP MCP Server（%d 个）：\n", len(remotes)))
	for _, s := range remotes {
		// Never echo the secret value back into model context; presence is all
		// the model needs to reason about the auth contract.
		secret := "未设置"
		if strings.TrimSpace(s.AuthSecret) != "" {
			secret = "已设置"
		}
		fmt.Fprintf(&b, "- %s (id=%s) url=%s auth=%s secret=%s 健康=%s 工具=%d",
			s.Name, s.ID, s.EndpointURL, s.AuthType, secret, s.HealthStatus.String(), len(s.Tools))
		if s.Managed {
			b.WriteString(" [企业下发]")
		}
		if s.RuntimeSyncStatus != "" {
			fmt.Fprintf(&b, " runtime=%s", s.RuntimeSyncStatus)
		}
		b.WriteString("\n")
	}
	locals := h.app.ListLocalMCPServers()
	statuses := map[string]bool{}
	for _, st := range h.app.GetLocalMCPServerStatuses() {
		statuses[st.ID] = st.Running
	}
	fmt.Fprintf(&b, "本地 stdio MCP Server（%d 个）：\n", len(locals))
	for _, s := range locals {
		state := "已停止"
		if statuses[s.ID] {
			state = "运行中"
		}
		fmt.Fprintf(&b, "- %s (id=%s) command=%s %s 状态=%s",
			s.Name, s.ID, s.Command, strings.Join(s.Args, " "), state)
		if s.Disabled {
			b.WriteString(" [已禁用]")
		}
		if s.AutoStart {
			b.WriteString(" [自启]")
		}
		if s.Managed {
			b.WriteString(" [企业下发]")
		}
		if s.RuntimeSyncStatus != "" {
			fmt.Fprintf(&b, " runtime=%s", s.RuntimeSyncStatus)
		}
		b.WriteString("\n")
	}
	if len(remotes) == 0 && len(locals) == 0 {
		return "没有已注册的 MCP Server。可用 action=\"add\" 新增：远端传 name+url，本地 stdio 传 name+command。"
	}
	return strings.TrimRight(b.String(), "\n")
}

func (h *IMMessageHandler) toolManageMCPAdd(args map[string]interface{}) string {
	name := strings.TrimSpace(stringVal(args, "name"))
	if name == "" {
		return "缺少 name 参数"
	}
	url := strings.TrimSpace(stringVal(args, "url"))
	endpointURL := strings.TrimSpace(stringVal(args, "endpoint_url"))
	if endpointURL != "" && url == "" {
		url = endpointURL
	}
	command := strings.TrimSpace(stringVal(args, "command"))
	switch {
	case url != "" && command != "":
		return "url 与 command 只能二选一：url 新增远端 HTTP Server，command 新增本地 stdio Server"
	case url != "":
		return h.toolManageMCPAddRemote(args, name, url)
	case command != "":
		return h.toolManageMCPAddLocal(args, name, command)
	default:
		return "缺少 url 或 command 参数：远端 HTTP Server 传 url，本地 stdio Server 传 command"
	}
}

func (h *IMMessageHandler) toolManageMCPAddRemote(args map[string]interface{}, name, url string) string {
	authType := strings.ToLower(strings.TrimSpace(stringVal(args, "auth_type")))
	switch authType {
	case "":
		authType = "none"
	case "none", "api_key", "bearer":
	default:
		return fmt.Sprintf("auth_type 只支持 none/api_key/bearer，收到 %q", authType)
	}
	entry := corelib.MCPServerEntry{
		ID:          fmt.Sprintf("%s-%d", sanitizeMCPID(name), time.Now().UnixMilli()),
		Name:        name,
		EndpointURL: url,
		AuthType:    authType,
		AuthSecret:  stringVal(args, "auth_secret"),
		Headers:     manageMCPStringMapFromAny(args["headers"]),
		CreatedAt:   time.Now().Format(time.RFC3339),
		Source:      corelib.MCPSourceManual,
	}
	if err := h.app.RegisterMCPServer(entry); err != nil {
		return fmt.Sprintf("注册远端 MCP Server 失败: %s", err.Error())
	}
	return fmt.Sprintf("已注册远端 MCP Server %q（id=%s）。工具探测在后台进行，稍后可用 action=\"tools\" 查看它暴露的工具。", name, entry.ID)
}

func (h *IMMessageHandler) toolManageMCPAddLocal(args map[string]interface{}, name, command string) string {
	// RegisterLocal validates command/args/env but not the working dir, and a
	// model-supplied path must pass the same spawn-root policy a hand-entered
	// one would. Store the resolved absolute path so the entry is canonical.
	workingDir, err := mcputil.ValidateWorkingDir(stringVal(args, "working_dir"))
	if err != nil {
		return fmt.Sprintf("working_dir 被拒绝: %s", err.Error())
	}
	entry := corelib.LocalMCPServerEntry{
		ID:         fmt.Sprintf("local-%d", time.Now().UnixNano()),
		Name:       name,
		Command:    command,
		Args:       stringSliceFromAny(args["args"]),
		Env:        manageMCPStringMapFromAny(args["env"]),
		WorkingDir: workingDir,
		CreatedAt:  time.Now().Format(time.RFC3339),
		Source:     corelib.MCPSourceManual,
	}
	if err := h.app.RegisterLocalMCPServer(entry); err != nil {
		return fmt.Sprintf("注册本地 MCP Server 失败: %s", err.Error())
	}
	return fmt.Sprintf("已注册本地 stdio MCP Server %q（id=%s）。注册不会立即启动进程：首次调用它的工具时按需拉起，或用 action=\"enable\" 立即启动、action=\"set_autostart\" 设为随应用自启。", name, entry.ID)
}

func (h *IMMessageHandler) toolManageMCPRemove(args map[string]interface{}) string {
	id, isLocal, errMsg := h.manageMCPResolve(args)
	if errMsg != "" {
		return errMsg
	}
	if isLocal {
		if err := h.app.UnregisterLocalMCPServer(id); err != nil {
			return fmt.Sprintf("移除本地 MCP Server 失败: %s", err.Error())
		}
		return fmt.Sprintf("已移除本地 MCP Server %s（运行中的进程已一并停止）。", id)
	}
	if err := h.app.UnregisterMCPServer(id); err != nil {
		return fmt.Sprintf("移除远端 MCP Server 失败: %s", err.Error())
	}
	return fmt.Sprintf("已移除远端 MCP Server %s。", id)
}

// toolManageMCPSetDisabled flips the Disabled flag of a LOCAL stdio entry and
// lets UpdateLocalMCPServer reconcile the runtime (disable stops the process,
// enable starts it). Remote MCPServerEntry has no Disabled field — its only
// lifecycle boundary is remove.
func (h *IMMessageHandler) toolManageMCPSetDisabled(args map[string]interface{}, disable bool) string {
	id, isLocal, errMsg := h.manageMCPResolve(args)
	if errMsg != "" {
		return errMsg
	}
	if !isLocal {
		return "enable/disable 只适用于本地 stdio MCP Server；远端 HTTP Server 没有 disabled 状态，如需更换配置请 remove 后重新 add。"
	}
	if h.app.mcpRegistry == nil {
		return "manage_mcp failed: MCP registry not initialized"
	}
	entry := h.app.mcpRegistry.findLocalServer(id)
	if entry == nil {
		return fmt.Sprintf("本地 MCP Server %s 不存在", id)
	}
	if entry.Disabled == disable {
		state := "已启用"
		if disable {
			state = "已禁用"
		}
		return fmt.Sprintf("本地 MCP Server %s 当前已经是%s，无需变更。", id, state)
	}
	if disable && entry.Source == corelib.MCPSourceMarket && entry.Capability != nil && h.app.isCapabilityManagedDeployment(entry.Capability.CapabilityID) {
		return "此 MCP 为企业强制下发，不可禁用。"
	}
	updated := *entry
	updated.Disabled = disable
	if err := h.app.UpdateLocalMCPServer(updated); err != nil {
		return fmt.Sprintf("更新本地 MCP Server 失败: %s", err.Error())
	}
	if disable {
		return fmt.Sprintf("已禁用本地 MCP Server %s：进程已停止，配置保留，之后可用 action=\"enable\" 恢复。", id)
	}
	return fmt.Sprintf("已启用本地 MCP Server %s：进程正在按新配置拉起（失败会记入 runtime 同步状态，可用 action=\"health_check\" 查看）。", id)
}

func (h *IMMessageHandler) toolManageMCPSetAutoStart(args map[string]interface{}) string {
	id, isLocal, errMsg := h.manageMCPResolve(args)
	if errMsg != "" {
		return errMsg
	}
	if !isLocal {
		return "set_autostart 只适用于本地 stdio MCP Server。"
	}
	// An omitted enabled flag must not silently turn autostart off.
	if _, present := args["enabled"]; !present {
		return "缺少 enabled 参数（true=随应用自启并立即拉起；false=取消自启）。"
	}
	enabled := boolVal(args, "enabled")
	if err := h.app.SetLocalMCPAutoStart(id, enabled); err != nil {
		return fmt.Sprintf("设置自启失败: %s", err.Error())
	}
	if enabled {
		return fmt.Sprintf("本地 MCP Server %s 已设为随应用自启，且已立即拉起。", id)
	}
	return fmt.Sprintf("本地 MCP Server %s 已取消自启（本次运行是否运行由 disabled 标志决定）。", id)
}

func (h *IMMessageHandler) toolManageMCPHealthCheck(args map[string]interface{}) string {
	id, isLocal, errMsg := h.manageMCPResolve(args)
	if errMsg != "" {
		return errMsg
	}
	if isLocal {
		return h.toolManageMCPHealthCheckLocal(id)
	}
	if err := h.app.CheckMCPServerHealth(id); err != nil {
		return fmt.Sprintf("远端 MCP Server %s 健康检查失败: %s", id, err.Error())
	}
	return fmt.Sprintf("远端 MCP Server %s 健康检查通过。", id)
}

// toolManageMCPHealthCheckLocal reports runtime state for a local stdio
// server. It is a check, not a start: enable / tools 按需拉起才是启动路径。
func (h *IMMessageHandler) toolManageMCPHealthCheckLocal(id string) string {
	running := false
	for _, st := range h.app.GetLocalMCPServerStatuses() {
		if st.ID == id {
			running = st.Running
			break
		}
	}
	if running {
		toolCount := 0
		if mgr := h.getLocalMCPManager(); mgr != nil {
			for _, ts := range mgr.GetAllTools() {
				if ts.ServerID == id {
					toolCount += len(ts.Tools)
				}
			}
		}
		return fmt.Sprintf("本地 MCP Server %s 正在运行，已发现 %d 个工具。", id, toolCount)
	}
	detail := "未运行（首次调用其工具时会按需拉起，或用 action=\"enable\" 立即启动）"
	if syncState, ok := loadMCPRuntimeSyncState(id); ok && syncState.Status != "ready" {
		detail = fmt.Sprintf("未运行，runtime 同步状态=%s（已重试 %d 次）：%s。runtime 状态为 needs_review 时需操作者在设置 → MCP 里人工确认重试；普通失败可用 action=\"enable\" 再试一次。", syncState.Status, syncState.Attempts, syncState.LastError)
	}
	return fmt.Sprintf("本地 MCP Server %s %s。", id, detail)
}

func (h *IMMessageHandler) toolManageMCPTools(args map[string]interface{}) string {
	id, isLocal, errMsg := h.manageMCPResolve(args)
	if errMsg != "" {
		return errMsg
	}
	if isLocal {
		return h.toolManageMCPToolsLocal(id)
	}
	if h.app.mcpRuntimeSyncPending(id) {
		return fmt.Sprintf("远端 MCP Server %s 的 runtime 同步尚未就绪（needs_review 时先由操作者在设置里确认 RetryMCPRuntimeSync），暂不能列出工具。", id)
	}
	views := h.app.GetMCPServerTools(id)
	if len(views) == 0 {
		return fmt.Sprintf("远端 MCP Server %s 暂无工具（可先 action=\"health_check\" 探测）。", id)
	}
	return formatManageMCPToolList(fmt.Sprintf("远端 MCP Server %s 暴露 %d 个工具：", id, len(views)), views)
}

// toolManageMCPToolsLocal starts the server on demand when it is stopped
// (the P0-1a "installation ⇒ runnable" path), then lists its discovered tools.
func (h *IMMessageHandler) toolManageMCPToolsLocal(id string) string {
	running := false
	for _, st := range h.app.GetLocalMCPServerStatuses() {
		if st.ID == id {
			running = st.Running
			break
		}
	}
	// A disabled entry must not be started by a tools listing — disabled is
	// the operator's "do not run this" state; enable is the explicit path.
	if entry := h.app.mcpRegistry.findLocalServer(id); entry != nil && entry.Disabled {
		return fmt.Sprintf("本地 MCP Server %s 已被禁用：先 action=\"enable\" 再查看工具。", id)
	}
	h.app.ensureLocalMCPManager()
	mgr := h.app.localMCPManager
	if mgr == nil {
		return "manage_mcp failed: local MCP manager not initialized"
	}
	if !running {
		if _, err := mgr.StartServerChecked(id); err != nil {
			return fmt.Sprintf("本地 MCP Server %s 启动失败: %s。runtime 状态为 needs_review 时需操作者在设置 → MCP 里人工确认重试。", id, err.Error())
		}
	}
	var views []MCPToolView
	for _, ts := range mgr.GetAllTools() {
		if ts.ServerID != id {
			continue
		}
		for _, t := range ts.Tools {
			views = append(views, MCPToolView{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
		}
	}
	if len(views) == 0 {
		return fmt.Sprintf("本地 MCP Server %s 已运行但暂未发现工具。", id)
	}
	return formatManageMCPToolList(fmt.Sprintf("本地 MCP Server %s 暴露 %d 个工具：", id, len(views)), views)
}

func formatManageMCPToolList(header string, views []MCPToolView) string {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n")
	for _, v := range views {
		desc := strings.TrimSpace(v.Description)
		if idx := strings.IndexAny(desc, "\r\n"); idx >= 0 {
			desc = desc[:idx]
		}
		if len([]rune(desc)) > 120 {
			desc = string([]rune(desc)[:120]) + "…"
		}
		if desc == "" {
			fmt.Fprintf(&b, "- %s\n", v.Name)
			continue
		}
		fmt.Fprintf(&b, "- %s: %s\n", v.Name, desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

// manageMCPStringMapFromAny tolerates the shapes a model may emit for
// headers/env: a JSON object, a JSON-encoded string, or an already-typed map.
func manageMCPStringMapFromAny(value interface{}) map[string]string {
	switch v := value.(type) {
	case map[string]string:
		return v
	case map[string]interface{}:
		out := make(map[string]string, len(v))
		for k, rv := range v {
			key := strings.TrimSpace(k)
			if key == "" {
				continue
			}
			switch r := rv.(type) {
			case string:
				if strings.TrimSpace(r) == "" {
					continue
				}
				out[key] = r
			case float64:
				out[key] = strconv.FormatFloat(r, 'f', -1, 64)
			case bool:
				out[key] = strconv.FormatBool(r)
			default:
				encoded, err := json.Marshal(rv)
				if err != nil {
					continue
				}
				out[key] = string(encoded)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil
		}
		var typed map[string]string
		if err := json.Unmarshal([]byte(trimmed), &typed); err == nil {
			return typed
		}
		var loose map[string]interface{}
		if err := json.Unmarshal([]byte(trimmed), &loose); err == nil {
			return manageMCPStringMapFromAny(loose)
		}
		return nil
	default:
		return nil
	}
}
