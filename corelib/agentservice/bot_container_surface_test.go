package agentservice

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

func TestNoneDesktopBotDropsDesktopToolsAndKeepsServerWeb(t *testing.T) {
	none := &coreAgentCallbacks{
		messageMetadata: map[string]string{"bot_desktop": "none"},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{
			"hub_bot": "1", "hub_bot_desktop": "none",
		}}},
	}
	if none.botUsesContainer() {
		t.Fatal("a bot without a desktop was sent into the container")
	}
	kept := map[string]string{}
	for _, tool := range none.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("desktop", "cloud desktop", nil),
		functionToolDefinition("local_computer", "the person's computer", nil),
		functionToolDefinition("browser", "host browser", nil),
		functionToolDefinition("computer_use", "drive the desktop", nil),
		functionToolDefinition("computer_observe", "look at the screen", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("read_file", "read the host", nil),
		functionToolDefinition("generate_pdf", "write to host workspace", nil),
		functionToolDefinition("bot_generate_pdf", "deliver PDF in chat", nil),
		functionToolDefinition("web_search", "search the public web", nil),
		functionToolDefinition("web_fetch", "fetch a public page", nil),
		functionToolDefinition("memory_search", "search memory", nil),
		functionToolDefinition("ask_user", "ask", nil),
		functionToolDefinition("delegate_task", "run a sub-agent on this machine", nil),
	}) {
		fn, _ := tool["function"].(map[string]interface{})
		desc, _ := fn["description"].(string)
		kept[tooldef.Name(tool)] = desc
	}
	for _, name := range []string{"desktop", "local_computer", "browser", "computer_use", "computer_observe", "bash", "read_file", "generate_pdf", "delegate_task"} {
		if _, ok := kept[name]; ok {
			t.Fatalf("none bot kept %s", name)
		}
	}
	for _, name := range []string{"web_search", "web_fetch", "memory_search", "ask_user", "bot_generate_pdf"} {
		if _, ok := kept[name]; !ok {
			t.Fatalf("none bot lost %s: %#v", name, kept)
		}
	}
	if strings.Contains(kept["web_search"], "desktop") || strings.Contains(kept["web_fetch"], "desktop") {
		t.Fatalf("search was moved onto the desktop network: %#v", kept)
	}
	if allowed, _ := none.IsToolCallAllowed("desktop", `{}`); allowed {
		t.Fatal("desktop call was allowed")
	}
	if allowed, _ := none.IsToolCallAllowed("browser", `{}`); allowed {
		t.Fatal("browser call was allowed")
	}
	if allowed, _ := none.IsToolCallAllowed("computer_observe", `{}`); allowed {
		t.Fatal("computer call was allowed")
	}
	if allowed, reason := none.IsToolCallAllowed("delegate_task", `{"request":"run"}`); allowed || reason == "" {
		t.Fatalf("delegate call allowed=%v reason=%q", allowed, reason)
	}

	normal := &coreAgentCallbacks{
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
	}
	normalKept := map[string]bool{}
	for _, tool := range normal.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("desktop", "cloud desktop", nil),
		functionToolDefinition("bot_generate_pdf", "deliver PDF in chat", nil),
		functionToolDefinition("browser", "host browser", nil),
		functionToolDefinition("computer_use", "drive the desktop", nil),
		functionToolDefinition("web_search", "host search", nil),
		functionToolDefinition("ask_user", "ask", nil),
	}) {
		normalKept[tooldef.Name(tool)] = true
	}
	if !normalKept["desktop"] || !normalKept["bot_generate_pdf"] || normalKept["browser"] || normalKept["computer_use"] || !normalKept["web_search"] || !normalKept["ask_user"] {
		t.Fatalf("ordinary bot surface changed: %#v", normalKept)
	}
}

func TestNoneDesktopRoomKeepsSayAndRefusesTheComputer(t *testing.T) {
	room := &coreAgentCallbacks{
		messageMetadata: map[string]string{"bot_desktop": "none", "bot_room": "1"},
		runtimeTools:    []agentruntime.ToolDefinition{{Name: "desktop"}},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{
			"hub_bot": "1", "hub_bot_desktop": "none",
		}}},
	}
	kept := map[string]bool{}
	for _, tool := range room.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("desktop", "say only", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("local_computer", "the person's computer", nil),
		functionToolDefinition("screenshot", "the screen", nil),
		functionToolDefinition("web_search", "search", nil),
		functionToolDefinition("local_task", "work on the person's computer", nil),
	}) {
		kept[tooldef.Name(tool)] = true
	}
	if !kept["desktop"] || !kept["web_search"] || !kept["local_task"] {
		t.Fatalf("room say was dropped: %#v", kept)
	}
	if kept["bash"] || kept["local_computer"] || kept["screenshot"] {
		t.Fatalf("the computer stayed on a bot that has none: %#v", kept)
	}
	if !room.IsToolAllowedForPromptProfile("desktop", agent.PromptProfileLight) {
		t.Fatal("a light room turn hid say")
	}
	if allowed, reason := room.IsToolCallAllowed("desktop", `{"action":"say","message":"你好","room":"room_1"}`); !allowed {
		t.Fatalf("say denied: %s", reason)
	}
	if allowed, reason := room.IsToolCallAllowed("desktop", `{"action":"bash","command":"id"}`); allowed || reason != "这个 bot 没有电脑" {
		t.Fatalf("bash allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := room.IsToolCallAllowed("desktop", `{`); allowed || reason != "这个 bot 没有电脑" {
		t.Fatalf("bad args allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := room.IsToolCallAllowed("screenshot", `{}`); allowed || reason != "这个 bot 没有电脑" {
		t.Fatalf("screenshot allowed=%v reason=%q", allowed, reason)
	}
	quiet := &coreAgentCallbacks{
		messageMetadata: map[string]string{"bot_desktop": "none"},
		runtimeTools:    []agentruntime.ToolDefinition{{Name: "desktop"}},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{
			"hub_bot": "1", "hub_bot_desktop": "none",
		}}},
	}
	for _, tool := range quiet.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("desktop", "cloud desktop", nil),
	}) {
		if tooldef.Name(tool) == "desktop" {
			t.Fatal("a none bot without a room kept the desktop tool")
		}
	}
	if quiet.IsToolAllowedForPromptProfile("desktop", agent.PromptProfileLight) {
		t.Fatal("a light none turn without a room kept the desktop")
	}
	if allowed, _ := quiet.IsToolCallAllowed("desktop", `{"action":"say","message":"hi"}`); allowed {
		t.Fatal("say without a room was allowed")
	}
}

func TestNoneDesktopCollabKeepsNotifyMainAndRefusesTheComputer(t *testing.T) {
	collab := &coreAgentCallbacks{
		messageMetadata: map[string]string{"bot_desktop": "none", "bot_collab": "1", "bot_wake": "1"},
		runtimeTools:    []agentruntime.ToolDefinition{{Name: "desktop"}},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{
			"hub_bot": "1", "hub_bot_desktop": "none",
		}}},
	}
	kept := map[string]bool{}
	for _, tool := range collab.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("desktop", "notify only", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("web_search", "search", nil),
	}) {
		kept[tooldef.Name(tool)] = true
	}
	if !kept["desktop"] || !kept["web_search"] || kept["bash"] {
		t.Fatalf("collab no-desktop surface wrong: %#v", kept)
	}
	if !collab.IsToolAllowedForPromptProfile("desktop", agent.PromptProfileLight) {
		t.Fatal("a light collab turn hid notify_main")
	}
	if allowed, reason := collab.IsToolCallAllowed("desktop", `{"action":"notify_main","kind":"reply","target":"bot_a1","reply_to":"n1","message":"你好"}`); !allowed {
		t.Fatalf("notify_main denied: %s", reason)
	}
	if allowed, reason := collab.IsToolCallAllowed("desktop", `{"action":"bash","command":"id"}`); allowed || reason != "这个 bot 没有电脑" {
		t.Fatalf("bash allowed=%v reason=%q", allowed, reason)
	}
}

func TestBotPDFStaysVisibleOnLightTurnsOnlyWhenModuleIsBound(t *testing.T) {
	bot := &coreAgentCallbacks{
		instance:           Instance{Metadata: map[string]string{"hub_bot": "1", "hub_bot_desktop": "none"}},
		runtimeToolInvoker: stubRuntimeInvoker{},
		runtimeTools:       []agentruntime.ToolDefinition{{Name: "bot_generate_pdf"}},
	}
	seen := map[string]bool{}
	for _, def := range bot.BuildTools("再来一次，生成PDF") {
		seen[tooldef.Name(def)] = true
	}
	if !seen["bot_generate_pdf"] || seen["generate_pdf"] || seen["desktop"] {
		t.Fatalf("no-desktop PDF tool surface: %#v", seen)
	}
	if !bot.IsToolAllowedForPromptProfile("bot_generate_pdf", agent.PromptProfileLight) {
		t.Fatal("light bot turn lost the PDF runtime tool")
	}
	if allowed, reason := bot.IsToolCallAllowed("bot_generate_pdf", `{"content":"report"}`); !allowed {
		t.Fatalf("no-desktop PDF call denied: %s", reason)
	}
	bot.runtimeTools = nil
	if bot.IsToolAllowedForPromptProfile("bot_generate_pdf", agent.PromptProfileLight) {
		t.Fatal("advertised PDF without a runtime handler")
	}
}

func TestBotKeepsLocalKnowledgeSearchOnLightTurnsOnlyWhenModuleIsBound(t *testing.T) {
	bot := &coreAgentCallbacks{
		instance:           Instance{Metadata: map[string]string{"hub_bot": "1"}},
		runtimeToolInvoker: stubRuntimeInvoker{},
		runtimeTools:       []agentruntime.ToolDefinition{{Name: "local_knowledge_search"}},
	}
	if !bot.IsToolAllowedForPromptProfile("local_knowledge_search", agent.PromptProfileLight) {
		t.Fatal("light bot turn lost the local knowledge search")
	}
	bot.runtimeTools = nil
	if bot.IsToolAllowedForPromptProfile("local_knowledge_search", agent.PromptProfileLight) {
		t.Fatal("advertised local knowledge search without a runtime handler")
	}
	employee := &coreAgentCallbacks{}
	if employee.IsToolAllowedForPromptProfile("local_knowledge_search", agent.PromptProfileLight) {
		t.Fatal("a digital employee gained the bot's local relay tool")
	}
}

func TestBotKeepsLocalTaskOnLightTurnsOnlyWhenModuleIsBound(t *testing.T) {
	bot := &coreAgentCallbacks{
		instance:           Instance{Metadata: map[string]string{"hub_bot": "1", "hub_bot_desktop": "none"}},
		runtimeToolInvoker: stubRuntimeInvoker{},
		runtimeTools:       []agentruntime.ToolDefinition{{Name: "local_task"}},
	}
	if !bot.IsToolAllowedForPromptProfile("local_task", agent.PromptProfileLight) {
		t.Fatal("light bot turn lost the local task tool")
	}
	bot.lastPromptProfile = agent.PromptProfileLight
	seen := map[string]bool{}
	for _, def := range bot.BuildTools("开发一个游戏") {
		seen[tooldef.Name(def)] = true
	}
	if !seen["local_task"] {
		t.Fatalf("light development turn lost local_task: %#v", seen)
	}
	bot.runtimeTools = nil
	if bot.IsToolAllowedForPromptProfile("local_task", agent.PromptProfileLight) {
		t.Fatal("advertised local task without a runtime handler")
	}
	employee := &coreAgentCallbacks{runtimeTools: []agentruntime.ToolDefinition{{Name: "local_task"}}}
	if employee.IsToolAllowedForPromptProfile("local_task", agent.PromptProfileLight) {
		t.Fatal("a digital employee gained the bot's local task tool")
	}
}

func TestBotModeKeepsContainerToolsAndDropsHostSystem(t *testing.T) {
	bot := &coreAgentCallbacks{
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
	}
	kept := map[string]bool{}
	for _, tool := range bot.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("read_file", "read the host", nil),
		functionToolDefinition("write_file", "write the host", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("craft_tool", "host script", nil),
		functionToolDefinition("screenshot", "host screen", nil),
		functionToolDefinition("browser", "host browser", nil),
		functionToolDefinition("desktop", "cloud desktop", nil),
		functionToolDefinition("web_search", "host search", nil),
		functionToolDefinition("ask_user", "ask", nil),
	}) {
		kept[tooldef.Name(tool)] = true
	}
	for _, name := range []string{"read_file", "write_file", "bash", "craft_tool", "screenshot", "browser"} {
		if kept[name] {
			t.Fatalf("bot kept host tool %s: %#v", name, kept)
		}
	}
	if !kept["desktop"] || !kept["web_search"] || !kept["web_fetch"] || !kept["ask_user"] {
		t.Fatalf("bot lost a container tool: %#v", kept)
	}
	employee := &coreAgentCallbacks{}
	if employee.botUsesContainer() || employee.botMissesContainer("read_file") || employee.botMissesContainer("bash") {
		t.Fatal("digital employee was moved onto the container")
	}
	same := employee.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("read_file", "read the host", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("web_search", "host search", nil),
	})
	if len(same) != 3 {
		t.Fatalf("digital employee surface changed: %#v", same)
	}
	phased := &coreAgentCallbacks{messageMetadata: map[string]string{"bot_phase": "execute"}}
	if !phased.botUsesContainer() || !phased.botMissesContainer("craft_tool") {
		t.Fatal("execute phase did not stay inside the container")
	}
}

func TestBotWebSearchUsesTheDesktopNetwork(t *testing.T) {
	previous := DesktopWeb
	t.Cleanup(func() { DesktopWeb = previous })
	var gotKind, gotTenant, gotUser, gotQuery, gotURL string
	var gotChars int
	DesktopWeb = func(_ context.Context, tenantID, userID, kind, query, rawURL string, maxChars int) (string, error) {
		gotKind, gotTenant, gotUser, gotQuery, gotURL, gotChars = kind, tenantID, userID, query, rawURL, maxChars
		return "from desktop", nil
	}
	bot := &coreAgentCallbacks{
		principal: Principal{TenantID: "maclaw-tenant", UserID: "service-account"},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{
			"hub_bot": "1", "hub_user_id": "alice", "hub_tenant_id": "tenant-a",
		}}},
	}
	if out := bot.executeWebSearch(map[string]interface{}{"query": "gcc"}); out != "from desktop" || gotKind != "search" || gotQuery != "gcc" || gotTenant != "tenant-a" || gotUser != "alice" {
		t.Fatalf("search out=%q kind=%s query=%s tenant=%s user=%s", out, gotKind, gotQuery, gotTenant, gotUser)
	}
	unbound := &coreAgentCallbacks{
		principal:      Principal{TenantID: "maclaw-tenant", UserID: "service-account"},
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
	}
	if out := unbound.executeWebSearch(map[string]interface{}{"query": "gcc"}); !strings.Contains(out, "not bound") || gotUser != "alice" {
		t.Fatalf("unbound search out=%q user=%s", out, gotUser)
	}
	if out := bot.executeWebFetch(map[string]interface{}{"url": "https://example.com", "max_chars": 32}); out != "from desktop" || gotKind != "fetch" || gotURL != "https://example.com" || gotChars != 32 {
		t.Fatalf("fetch out=%q kind=%s url=%s chars=%d", out, gotKind, gotURL, gotChars)
	}
	DesktopWeb = nil
	if out := bot.executeWebSearch(map[string]interface{}{"query": "gcc"}); !strings.Contains(out, "desktop network") {
		t.Fatalf("bot fell through to the host: %s", out)
	}
	employee := &coreAgentCallbacks{principal: Principal{TenantID: "tenant-a", UserID: "alice"}}
	if employee.botUsesContainer() {
		t.Fatal("digital employee entered the container")
	}
}

func TestBotKeepsTheRemoteSSHTool(t *testing.T) {
	bare := &coreAgentCallbacks{
		runtimeRequest: ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
	}
	bareKept := map[string]bool{}
	for _, tool := range bare.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("ssh", "semantic command only", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("desktop", "cloud desktop", nil),
	}) {
		bareKept[tooldef.Name(tool)] = true
	}
	if bareKept["ssh"] || bareKept["bash"] || !bareKept["desktop"] {
		t.Fatalf("ssh appeared without a configured host: %#v", bareKept)
	}

	bot := &coreAgentCallbacks{
		allowDirectSSH:         true,
		runtimeRequest:         ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
		dynamicSemanticManaged: true,
		dynamicSemanticSurface: &coreDynamicSemanticSurface{
			grants: map[string]coretool.InvocationGrant{
				"ssh": {AdapterName: "host_shell_execute_remote_host", SelectionID: "sel-ssh"},
			},
		},
	}
	entry, ok := agent.LookupCoreTool("ssh")
	if !ok {
		t.Fatal("ssh tool missing")
	}
	actionBefore := fmt.Sprintf("%p", entry.Properties["action"])
	kept := map[string]string{}
	for _, tool := range bot.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("read_file", "read the host", nil),
		functionToolDefinition("bash", "host shell", nil),
		functionToolDefinition("host_shell_execute_local", "local shell", nil),
		functionToolDefinition("host_shell_execute_remote_host", "bound session", nil),
		functionToolDefinition("ssh", "semantic command only", nil),
		functionToolDefinition("desktop", "cloud desktop", nil),
	}) {
		fn, _ := tool["function"].(map[string]interface{})
		desc, _ := fn["description"].(string)
		kept[tooldef.Name(tool)] = desc
	}
	for _, name := range []string{"read_file", "bash", "host_shell_execute_local", "host_shell_execute_remote_host"} {
		if _, ok := kept[name]; ok {
			t.Fatalf("bot kept host tool %s", name)
		}
	}
	if !strings.Contains(kept["ssh"], "Manage remote SSH") || !strings.Contains(kept["desktop"], "cloud desktop") {
		t.Fatalf("bot ssh surface: %#v", kept)
	}
	if fmt.Sprintf("%p", entry.Properties["action"]) != actionBefore {
		t.Fatal("ssh action schema was replaced")
	}
	if !bot.IsToolAllowedForPromptProfile("ssh", agent.PromptProfileLight) {
		t.Fatal("a short bot turn hid ssh")
	}
	employee := &coreAgentCallbacks{allowDirectSSH: true}
	if employee.IsToolAllowedForPromptProfile("ssh", agent.PromptProfileLight) {
		t.Fatal("a light digital-employee turn gained ssh")
	}
	same := employee.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("ssh", "semantic command only", nil),
		functionToolDefinition("bash", "host shell", nil),
	})
	if len(same) != 2 {
		t.Fatalf("digital employee surface changed: %#v", same)
	}
	fn, _ := same[0]["function"].(map[string]interface{})
	if fn["description"] != "semantic command only" {
		t.Fatalf("digital employee ssh definition changed: %#v", fn)
	}

	bot.messageMetadata = map[string]string{"bot_phase": "plan"}
	blocked := bot.ExecuteToolStructured("ssh", `{"action":"exec","command":"nvidia-smi"}`)
	if !strings.Contains(blocked.Result, desktopbot.PlanPhaseNextStep) || strings.Contains(blocked.Result, "plan phase blocks") {
		t.Fatalf("plan exec: %+v", blocked)
	}
	listed := bot.ExecuteToolCall("ssh", `{"action":"list"}`, "call-ssh")
	if listed.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(listed.Result, "无活跃") || strings.Contains(listed.Result, "host_call") || strings.Contains(listed.Result, "plan phase blocks") {
		t.Fatalf("plan list: %+v", listed)
	}
}

func TestBotSSHWithoutAHostReachesTheSSHDenial(t *testing.T) {
	bot := &coreAgentCallbacks{
		runtimeRequest:         ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}},
		dynamicSemanticManaged: true,
		dynamicSemanticSurface: &coreDynamicSemanticSurface{
			grants: map[string]coretool.InvocationGrant{
				"ssh": {AdapterName: "host_shell_execute_remote_host", SelectionID: "sel-ssh"},
			},
		},
	}
	kept := map[string]bool{}
	for _, tool := range bot.finishToolSurface([]map[string]interface{}{
		functionToolDefinition("ssh", "semantic command only", nil),
		functionToolDefinition("host_shell_execute_remote_host", "bound session", nil),
		functionToolDefinition("desktop", "cloud desktop", nil),
	}) {
		kept[tooldef.Name(tool)] = true
	}
	if kept["ssh"] || kept["host_shell_execute_remote_host"] || !kept["desktop"] {
		t.Fatalf("unconfigured surface: %#v", kept)
	}
	out := bot.ExecuteToolCall("ssh", `{"action":"list"}`, "call-1")
	if !strings.Contains(out.Result, "no direct SSH") || strings.Contains(out.Result, "host_call") || strings.Contains(out.Result, "desktop container") {
		t.Fatalf("denial: %+v", out)
	}
}
