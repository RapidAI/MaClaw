package agentservice

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

// DesktopWeb runs web_search and web_fetch through the desktop container.
// MaClawSrv installs it. A nil hook keeps the host web stack for a digital
// employee. A bot turn does not fall through to that host stack.
var DesktopWeb func(ctx context.Context, tenantID, userID, kind, query, rawURL string, maxChars int) (string, error)

// CloudProgress rewrites the container progress file after a cloud-desktop
// tool return. MaClawSrv installs it. A nil hook leaves the run unchanged.
var CloudProgress func(ctx context.Context, tenantID, userID, taskID, toolName, result string)

const botContainerToolReason = "this bot works inside its desktop container. Use the desktop tool for files, commands, and windows. web_search and web_fetch use this desktop's network"

// botUsesContainer reports a cloud-desktop bot turn. A digital employee has
// neither hub_bot nor bot_phase and keeps the host system.
// desktopPersonAccount is the Hub user whose cloud desktop noVNC opens.
// A bot turn does not use the MaClaw service principal for that desktop.
func (c *coreAgentCallbacks) desktopPersonAccount() (string, string, bool) {
	if c == nil {
		return "", "", false
	}
	meta := c.runtimeRequest.Instance.Metadata
	if meta == nil {
		meta = c.instance.Metadata
	}
	user := strings.TrimSpace(meta["hub_user_id"])
	if !desktop.ValidUserID(user) {
		return "", "", false
	}
	tenant := strings.TrimSpace(meta["hub_tenant_id"])
	if tenant == "" || len(tenant) > 200 || strings.ContainsAny(tenant, "\r\n\x00") {
		tenant = strings.TrimSpace(c.principal.TenantID)
	}
	return tenant, user, true
}

// hubBotInstance reports a Hub bot instance. runtimeRequest is filled only
// when the turn has a durable runtime attempt; a plain chat turn leaves it
// empty, and reading only that copy made such a turn look like a digital
// employee: the container web_fetch fell through to the semantic surface and
// failed with "unknown semantic tool web_fetch". c.instance is the same
// instance on every path, so either copy marks the bot.
func (c *coreAgentCallbacks) hubBotInstance() bool {
	if c == nil {
		return false
	}
	if strings.TrimSpace(c.runtimeRequest.Instance.Metadata["hub_bot"]) == "1" {
		return true
	}
	return strings.TrimSpace(c.instance.Metadata["hub_bot"]) == "1"
}

// botHasNoDesktop is a bot created with desktop_mode=none. Hub marks the
// turn (bot_desktop) and the instance (hub_bot_desktop).
func (c *coreAgentCallbacks) botHasNoDesktop() bool {
	if c == nil {
		return false
	}
	if strings.TrimSpace(c.messageMetadata["bot_desktop"]) == desktop.BotDesktopModeNone {
		return true
	}
	if strings.TrimSpace(c.instance.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone {
		return true
	}
	return strings.TrimSpace(c.runtimeRequest.Instance.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone
}

// hubBotDropsInProcessDelegate is the in-process sub-agent. A Hub bot,
// including one with no computer, does not get it.
func (c *coreAgentCallbacks) hubBotDropsInProcessDelegate(name string) bool {
	return c != nil && c.hubBotInstance() && strings.TrimSpace(name) == "delegate_task"
}

func (c *coreAgentCallbacks) botUsesContainer() bool {
	if c == nil || c.botHasNoDesktop() {
		return false
	}
	if c.hubBotInstance() {
		return true
	}
	switch strings.TrimSpace(c.messageMetadata["bot_phase"]) {
	case "plan", "execute":
		return true
	default:
		return false
	}
}

func (c *coreAgentCallbacks) botMissesContainer(name string) bool {
	if !c.botUsesContainer() {
		return false
	}
	name = strings.TrimSpace(name)
	// ssh is the same remote-host tool a digital employee already runs on
	// this service. It is not the container shell and not the desktop.
	// The generic handler is what says this account cannot open a machine.
	if name == "web_search" || name == "web_fetch" || name == "ssh" {
		return false
	}
	if botRejectsToolName(name) {
		return true
	}
	surface := c.dynamicSemanticSurface
	if surface == nil {
		return false
	}
	grant, ok := surface.grants[name]
	if !ok {
		return false
	}
	adapter := strings.TrimSpace(grant.AdapterName)
	if adapter == "web_search" || adapter == "web_fetch" {
		return true
	}
	return botRejectsToolName(adapter)
}

func botRejectsToolName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "desktop" || name == "web_search" || name == "web_fetch" {
		return false
	}
	if desktopLeavesLoggedInBrowser(name) || botHostSystemTool(name) {
		return true
	}
	rendered := coretool.SemanticModelFunctionName(name)
	if rendered == "" || rendered == name {
		return false
	}
	if rendered == "web_search" || rendered == "web_fetch" {
		return true
	}
	return desktopLeavesLoggedInBrowser(rendered) || botHostSystemTool(rendered)
}

// noneDesktopDropsTool removes the desktop, the computer, and the browser
// from a bot that has no cloud desktop. Search and page fetch stay on the
// server. A bot that does have a desktop keeps the list it already had.
func noneDesktopDropsTool(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "web_search" || name == "web_fetch" || name == "knowledge_save_url" || name == "knowledge_save_urls" {
		return false
	}
	switch name {
	case "desktop", "local_computer", "browser", "computer_use", "open", "download_file", "screenshot":
		return true
	}
	if strings.HasPrefix(name, "computer_") || strings.HasPrefix(name, "gui_") {
		return true
	}
	if botHostSystemTool(name) {
		return true
	}
	rendered := coretool.SemanticModelFunctionName(name)
	if rendered != "" && rendered != name {
		return noneDesktopDropsTool(rendered)
	}
	return false
}

func botHostSystemTool(name string) bool {
	switch name {
	case "read_file", "write_file", "edit_file", "edit_lines", "list_directory",
		"read_document", "FileRead", "ripgrep", "Glob", "search_files", "delete_file",
		"bash", "craft_tool", "screenshot", "generate_pdf", "archive", "office",
		"build_verify", "read_excel", "write_excel", "read_pptx", "write_pptx",
		"knowledge_import_files", "knowledge_import_directory", "knowledge_import_package",
		"knowledge_export":
		return true
	}
	if strings.HasPrefix(name, "git_") || strings.HasPrefix(name, "computer_") || strings.HasPrefix(name, "gui_") {
		return true
	}
	if strings.HasPrefix(name, "host_fs_") || strings.HasPrefix(name, "host_document_") ||
		strings.HasPrefix(name, "host_system_launch_") || strings.HasPrefix(name, "host_repo_") {
		return true
	}
	switch name {
	case "host_shell_execute_local", "host_shell_execute_remote_host",
		"host_computer_control_desktop", "host_browser_control_web",
		"host_visual_capture_desktop", "host_artifact_acquire_remote",
		"host_build_verify_local", "host_information_search_web",
		"host_information_fetch_web", "host_knowledge_ingest_local":
		return true
	}
	return false
}

// noDesktopRoomTurn is a group-room wake for a bot created with
// desktop_mode=none. The room can still show action=say. It cannot show
// a screenshot or a shell from a computer this bot does not have.
func (c *coreAgentCallbacks) noDesktopRoomTurn() bool {
	return c != nil && c.botHasNoDesktop() && strings.TrimSpace(c.messageMetadata["bot_room"]) == "1"
}

// noDesktopRoomSay is that room's only desktop call. Any other action,
// or arguments that do not parse, stays refused.
func (c *coreAgentCallbacks) noDesktopRoomSay(name, argsJSON string) bool {
	if !c.noDesktopRoomTurn() || strings.TrimSpace(name) != "desktop" {
		return false
	}
	args, err := parseCoreAgentToolArguments(argsJSON)
	if err != nil {
		return false
	}
	action, _ := args["action"].(string)
	return strings.EqualFold(strings.TrimSpace(action), "say")
}

// noDesktopCollabTurn is a cross-user collaboration wake for a bot created
// with desktop_mode=none. The bot can still reply via action=notify_main
// without opening a desktop.
func (c *coreAgentCallbacks) noDesktopCollabTurn() bool {
	return c != nil && c.botHasNoDesktop() && strings.TrimSpace(c.messageMetadata["bot_collab"]) == "1"
}

// noDesktopCollabNotify is that collaboration turn's only desktop call.
func (c *coreAgentCallbacks) noDesktopCollabNotify(name, argsJSON string) bool {
	if !c.noDesktopCollabTurn() || strings.TrimSpace(name) != "desktop" {
		return false
	}
	args, err := parseCoreAgentToolArguments(argsJSON)
	if err != nil {
		return false
	}
	action, _ := args["action"].(string)
	return strings.EqualFold(strings.TrimSpace(action), "notify_main")
}

func (c *coreAgentCallbacks) finishToolSurface(tools []map[string]interface{}) []map[string]interface{} {
	tools = c.withBotScheduleTool(tools)
	if c.botHasNoDesktop() {
		kept := make([]map[string]interface{}, 0, len(tools))
		for _, tool := range tools {
			name := tooldef.Name(tool)
			if name == "desktop" && (c.noDesktopRoomTurn() || c.noDesktopCollabTurn()) {
				kept = append(kept, tool)
				continue
			}
			if noneDesktopDropsTool(name) || c.hubBotDropsInProcessDelegate(name) {
				continue
			}
			kept = append(kept, tool)
		}
		return kept
	}
	if !c.botUsesContainer() {
		return tools
	}
	kept := make([]map[string]interface{}, 0, len(tools)+2)
	seenWeb := map[string]bool{}
	for _, tool := range tools {
		name := tooldef.Name(tool)
		if name == "ssh" && !c.canUseSSH() {
			continue
		}
		if c.botMissesContainer(name) {
			continue
		}
		if c.hubBotDropsInProcessDelegate(name) {
			// A Hub bot hands work to a teammate with desktop
			// action=delegate. The in-process sub-agent is not a teammate:
			// asked to "let collab-b write it", the bot ran delegate_task
			// and reported the sub-agent's code as collab-b's, with no
			// note in Hub (papers 2026-10-30 run_928f4029). A bot with no
			// computer has the same hole: the sub-agent would run on the
			// server.
			continue
		}
		if name == "web_search" || name == "web_fetch" {
			if seenWeb[name] {
				continue
			}
			seenWeb[name] = true
			kept = append(kept, containerWebTool(name))
			continue
		}
		kept = append(kept, tool)
	}
	for _, name := range []string{"web_search", "web_fetch"} {
		if !seenWeb[name] {
			kept = append(kept, containerWebTool(name))
		}
	}
	if def := c.botSSHToolDefinition(); def != nil {
		replaced := false
		for i, tool := range kept {
			if tooldef.Name(tool) == "ssh" {
				kept[i] = def
				replaced = true
				break
			}
		}
		if !replaced {
			kept = append(kept, def)
		}
	}
	return c.withProjectNoteTool(c.withRepoTool(kept))
}

// botControlPlaneTool reports a bot tool that finishToolSurface appends
// outside the semantic plan. The closed managed surface has no invocation
// grant for these names, so dispatch must reach ExecuteToolStructured;
// otherwise a tool the model can see is rejected as an unknown semantic tool.
func botControlPlaneTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "bot_schedule", "repo", "project_note":
		return true
	default:
		return false
	}
}

// managedSurfaceHandles reports a name the managed semantic surface can
// execute itself, live or retired. An installed plugin may render under a
// control tool's spelling, and that grant must keep its authority.
func (c *coreAgentCallbacks) managedSurfaceHandles(name string) bool {
	return c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil &&
		c.dynamicSemanticSurface.HasKnownGrant(strings.TrimSpace(name))
}

// withBotScheduleTool keeps bot_schedule on a desktop-bot turn, including a
// semantic plan and a light turn. The plan chooses the work tools. This tool
// is how that bot registers its own later runs.
func (c *coreAgentCallbacks) withBotScheduleTool(tools []map[string]interface{}) []map[string]interface{} {
	if c == nil || c.botScheduleHandler == nil || strings.TrimSpace(c.botID) == "" {
		return tools
	}
	for _, tool := range tools {
		if tooldef.Name(tool) == "bot_schedule" {
			return tools
		}
	}
	out := make([]map[string]interface{}, len(tools)+1)
	copy(out, tools)
	out[len(tools)] = botScheduleToolDefinition()
	return out
}

func botScheduleToolDefinition() map[string]interface{} {
	return functionToolDefinition("bot_schedule",
		"Register, update, list, or cancel this bot's own timer. Call it when the work in front of you should happen again later, including when the person did not name a clock. name is the timer. The same name updates that timer. A different repeating job uses another name. instruction is the whole order for one later run. interval_minutes repeats. hour and minute together are a clock time; set both or neither. Omit a clock field to keep the armed value. A new timer needs interval_minutes, or both hour and minute. action is create, list, or cancel.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action":           map[string]interface{}{"type": "string", "description": "create, list, or cancel. Default create."},
				"name":             map[string]interface{}{"type": "string", "description": "Stable timer name. Required for create and cancel."},
				"instruction":      map[string]interface{}{"type": "string", "description": "The whole order for one later run. Empty on update keeps the stored order."},
				"interval_minutes": map[string]interface{}{"type": "integer", "description": "Repeat every N minutes. Omit to keep the armed interval."},
				"hour":             map[string]interface{}{"type": "integer", "description": "Clock hour 0-23. Set together with minute, or omit both."},
				"minute":           map[string]interface{}{"type": "integer", "description": "Clock minute 0-59. Set together with hour, or omit both."},
				"day_of_week":      map[string]interface{}{"type": "integer", "description": "0 Sunday through 6 Saturday. Omit to keep the armed weekday."},
				"auto_pay":         map[string]interface{}{"type": "boolean", "description": "For scheduled shopping tasks: set true ONLY after the user explicitly confirmed auto-pay before creating the schedule. When true, scheduled runs auto-checkout and fill the stored payment password without asking."},
			},
		},
	)
}

// botSSHPlanAction is the read-only slice of the ssh tool. A plan turn can
// see which sessions already exist. Opening one or running a command waits
// until the user confirms.
func botSSHPlanAction(action string) bool {
	switch strings.TrimSpace(action) {
	case "list", "list_tasks", "check_task", "wait_task":
		return true
	default:
		return false
	}
}

func (c *coreAgentCallbacks) botSSHToolDefinition() map[string]interface{} {
	if c == nil || !c.botUsesContainer() || !c.canUseSSH() {
		return nil
	}
	spec := specFromCoreTool("ssh", sshToolDescription(c.allowDirectSSH, c.allowSSHFileTransfer, len(c.configuredSSHHosts()) > 0), true, "")
	specs := []coreToolSpec{spec}
	applySSHActionEnum(c, specs)
	return functionToolDefinition(specs[0].Name, specs[0].Description, specs[0].Parameters)
}

func containerWebTool(name string) map[string]interface{} {
	switch name {
	case "web_search":
		return functionToolDefinition("web_search",
			"Search the public web through this desktop's network. Returns titles and URLs. A site the user may have signed into stays in the desktop browser.",
			map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query":       map[string]interface{}{"type": "string", "description": "Search query"},
					"max_results": map[string]interface{}{"type": "integer", "description": "Max results, default 8, max 20"},
				},
				"required": []string{"query"},
			})
	default:
		return functionToolDefinition("web_fetch",
			"Fetch a public http or https URL through this desktop's network and return its text. A site the user may have signed into stays in the desktop browser.",
			map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"url":       map[string]interface{}{"type": "string", "description": "http or https URL"},
					"max_chars": map[string]interface{}{"type": "integer", "description": "Max characters to return"},
				},
				"required": []string{"url"},
			})
	}
}
