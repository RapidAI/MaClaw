package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
)

const desktopCapabilityResultRunes = 24000

// desktopCapability serves the account-wide MCP servers and skills. The
// document is on this turn's user config, pushed by Hub. HTTP MCP is called
// from here. Stdio MCP runs in the account cloud desktop from the saved
// command and env, so the person's own computer can be off.
func desktopCapability(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) (string, error) {
	if action == "cap_mcp" {
		// Listing tools is a read. Calling one waits for the execute phase.
		if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" && strings.TrimSpace(desktopArg(args, "mcp_tool")) != "" {
			return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
		}
	}
	// Deleting the built-in host is impossible in either phase. Deferring it
	// would tell the model to retry the removal in execute, and LookupMCP
	// would then answer with the call path (local_task, or turned off).
	if err := builtinHostRemovalError(action, args); err != nil {
		return "", err
	}
	if action == "cap_install" || action == "cap_remove" {
		// Installing or removing a capability changes the account, so it
		// waits for the execute phase like every other write.
		if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" {
			return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
		}
	}
	doc, err := desktopCapabilityDoc(ctx)
	if err != nil {
		return "", err
	}
	switch action {
	case "cap_list":
		return botcapability.Catalog(doc), nil
	case "cap_skill":
		skill, err := botcapability.LookupSkill(doc, desktopArg(args, "name"))
		if err != nil {
			return "", err
		}
		text := skill.Body
		if skill.Description != "" {
			withDesc := skill.Description + "\n\n" + skill.Body
			if utf8.RuneCountInString(withDesc) <= desktopCapabilityResultRunes {
				text = withDesc
			}
		}
		return text, nil
	case "cap_mcp":
		return desktopCapabilityMCP(ctx, scope, doc, args)
	case "cap_search":
		return desktopCapabilitySearch(ctx, scope, args)
	case "cap_install":
		return desktopCapabilityInstall(ctx, scope, doc, args)
	case "cap_remove":
		return desktopCapabilityApplyUpdate(ctx, action, doc, args)
	default:
		return "", fmt.Errorf("unknown capability action %s", action)
	}
}

// desktopCapabilityPrompt names the MCP servers and skills on this turn.
// Skill bodies stay out of the prompt; the bot reads one with cap_skill.
func desktopCapabilityPrompt(request agentruntime.TurnRequest) string {
	cfg, ok := turnAppConfig(request)
	if !ok {
		return ""
	}
	doc, err := botcapability.Parse(cfg.DesktopBotCapabilities)
	if err != nil {
		return ""
	}
	catalog := botcapability.Catalog(doc)
	if !strings.Contains(catalog, "action=cap_") {
		return ""
	}
	return "This account's MCP servers and skills, shared by every bot of this user: " + catalog + " " +
		"Follow a skill after action=cap_skill. action=cap_mcp with only mcp_server lists that server's tools. Call one with mcp_tool and mcp_arguments. " +
		"Through cap_mcp you ARE an MCP client of each of these servers; do not claim you have no MCP client or cannot reach one. " +
		"Every MCP server is self-describing: a call that starts or changes work is followed through that same server's own read or status tools, whose result names the state and the next operation. The call that started the work also names that server's own tools. Drive that loop yourself — confirm, continue, or retry as the state says — instead of handing the next step back to the person. When the work outlasts this turn, register bot_schedule with an instruction that names the server, the query, and how to report, so a later run keeps watching it. " +
		"action=cap_search with query= finds MCP servers and skills the same way the main agent does. action=cap_install with cap_kind=mcp|skill and spec= adds one you define, or with skill_id= or mcp_id=, source=, and install_ref= when the search row prints one, installs that result. Use the install line from the search result as the call. Either way it shows in the person's MBot settings and can be used right away. action=cap_remove removes one. When the person asks for a capability you do not have, search and install it instead of declining. "
}

func desktopCapabilityDoc(ctx context.Context) (botcapability.Document, error) {
	// A cap_install earlier in this same turn supersedes the fixed snapshot:
	// the write already went to Hub, so the overlay is the newer document.
	if doc, ok := desktopCapabilityOverlayFor(ctx).get(); ok {
		return doc, nil
	}
	cfg, _ := ctx.Value(desktopAppConfigKey{}).(corelib.AppConfig)
	doc, err := botcapability.Parse(cfg.DesktopBotCapabilities)
	if err != nil {
		log.Printf("[desktop-cap] read settings: %v", err)
		return botcapability.Document{}, fmt.Errorf("bot MCP and skill settings could not be read")
	}
	return doc, nil
}

func desktopCapabilityMCP(ctx context.Context, scope agentruntime.Scope, doc botcapability.Document, args map[string]any) (string, error) {
	server, err := botcapability.LookupMCP(doc, desktopArg(args, "mcp_server"))
	if err != nil {
		return "", err
	}
	if !server.Allows(scope.InstanceID, desktopBotID(ctx)) {
		return "", fmt.Errorf("MCP %s is not enabled for this bot", server.Name)
	}
	tool := desktopArg(args, "mcp_tool")
	if tool == "" {
		return desktopCapabilityMCPList(ctx, scope, server)
	}
	rawArgs, err := desktopCapabilityArgs(args["mcp_arguments"])
	if err != nil {
		return "", err
	}
	found, err := desktopMCPFindTool(ctx, scope, server, tool)
	if err != nil {
		return "", fmt.Errorf("%s", scrubServerSecrets(err.Error(), server))
	}
	if err := mcp.RejectSchema(found.InputSchema); err != nil {
		return "", err
	}
	return joinCapabilityResult(trimCapabilityResult(text), desktopMCPFollow(ctx, scope, server, tool)), nil
}

func desktopCapabilityMCPList(ctx context.Context, scope agentruntime.Scope, server botcapability.Server) (string, error) {
	tools, err := desktopMCPTools(ctx, scope, server)
	if err != nil {
		return "", fmt.Errorf("%s", scrubServerSecrets(err.Error(), server))
	}
	return trimCapabilityResult(scrubServerSecrets(mcp.FormatListedTools(tools), server)), nil
}

type desktopBotIDKey struct{}

func desktopBotID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(desktopBotIDKey{}).(string)
	return strings.TrimSpace(id)
}

func desktopMCPConfig(scope agentruntime.Scope, ctx context.Context, server botcapability.Server) mcp.MCPServerConfig {
	return mcp.MCPServerConfig{
		EndpointURL:  server.URL,
		Transport:    "streamable-http",
		Headers:      server.Headers,
		APIKey:       server.AuthSecret,
		SessionScope: strings.Join([]string{scope.TenantID, scope.UserID, scope.InstanceID, desktopBotID(ctx), server.ID, botcapability.ConfigStamp(server)}, "\x00"),
	}
}

func desktopMCPTools(ctx context.Context, scope agentruntime.Scope, server botcapability.Server) ([]mcp.ToolEntry, error) {
	switch server.Transport {
	case "http":
		callCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		return mcp.ListToolEntries(callCtx, desktopMCPConfig(scope, ctx, server))
	case "stdio":
		raw, err := desktopMCPStdio(ctx, scope, server, "tools/list", map[string]any{})
		if err != nil {
			return nil, err
		}
		return mcp.ParseToolEntries(raw), nil
	default:
		return nil, fmt.Errorf("MCP %s has an unknown transport", server.Name)
	}
}

func desktopMCPFindTool(ctx context.Context, scope agentruntime.Scope, server botcapability.Server, name string) (mcp.ToolEntry, error) {
	tools, err := desktopMCPTools(ctx, scope, server)
	if err != nil {
		return mcp.ToolEntry{}, err
	}
	var found *mcp.ToolEntry
	for i := range tools {
		if tools[i].ToolName != name {
			continue
		}
		if found != nil {
			return mcp.ToolEntry{}, fmt.Errorf("MCP %s tool %s is listed more than once", server.Name, name)
		}
		found = &tools[i]
	}
	if found == nil {
		return mcp.ToolEntry{}, fmt.Errorf("MCP %s has no tool %s", server.Name, name)
	}
	return *found, nil
}

func desktopMCPInvoke(ctx context.Context, scope agentruntime.Scope, server botcapability.Server, tool string, args map[string]any) (string, error) {
	switch server.Transport {
	case "http":
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		return mcp.CallToolOnce(callCtx, desktopMCPConfig(scope, ctx, server), tool, args)
	case "stdio":
		return desktopMCPStdioCall(ctx, scope, server, tool, args)
	default:
		return "", fmt.Errorf("MCP %s has an unknown transport", server.Name)
	}
}

func refuseDesktopMCP(ctx context.Context, scope agentruntime.Scope, server botcapability.Server, tool mcp.ToolEntry, args map[string]any) error {
	stamp, err := botcapability.BindingStamp(server, tool.ToolName, tool.InputSchema, args)
	if err != nil || stamp == "" {
		return fmt.Errorf("MCP %s approval could not be bound", server.Name)
	}
	label := "MCP " + oneCapabilityLine(server.Name) + "/" + oneCapabilityLine(tool.ToolName)
	call := desktopbot.DangerCall{Action: "mcp", Command: label + "\n" + stamp}
	verdict, ok := "", false
	if desktopDangerReview != nil {
		verdict, ok = desktopDangerReview(ctx, call)
	}
	result := desktopbot.GateDanger(desktopbot.DangerInput{
		Call:      call,
		Verdict:   verdict,
		VerdictOK: ok,
		Key:       desktopDangerKey(scope, call),
		Now:       desktopbot.DangerNow(),
	})
	if result.Ask.Text != "" {
		desktopbot.NoteDangerAsk(desktopDangerAskKeys(scope), result.Ask)
		desktopNoteAskOrTakeover(scope.RunID)
	}
	if result.Run {
		return nil
	}
	return fmt.Errorf("%s", result.Error)
}

func oneCapabilityLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > 40 {
		s = string([]rune(s)[:40])
	}
	return s
}

func scrubServerSecrets(text string, server botcapability.Server) string {
	secrets := map[string]string{}
	add := func(key, value string) {
		value = strings.TrimSpace(value)
		if utf8.RuneCountInString(value) < 4 {
			return
		}
		secrets[key] = value
	}
	add("auth", server.AuthSecret)
	if server.AuthSecret != "" {
		add("bearer", "Bearer "+server.AuthSecret)
	}
	n := 0
	for _, value := range server.Headers {
		add(fmt.Sprintf("h%d", n), value)
		n++
	}
	for key, value := range server.Env {
		add("e"+key, value)
	}
	return desktopScrubSecrets(text, secrets)
}

func desktopCapabilityArgs(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	switch t := v.(type) {
	case map[string]any:
		return t, nil
	case string:
		t = strings.TrimSpace(t)
		if t == "" {
			return map[string]any{}, nil
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(t), &out); err != nil || out == nil {
			return nil, fmt.Errorf("mcp_arguments must be a JSON object")
		}
		return out, nil
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return nil, fmt.Errorf("mcp_arguments must be an object")
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil || out == nil {
			return nil, fmt.Errorf("mcp_arguments must be an object")
		}
		return out, nil
	}
}

func trimCapabilityResult(text string) string {
	if utf8.RuneCountInString(text) <= desktopCapabilityResultRunes {
		return text
	}
	return string([]rune(text)[:desktopCapabilityResultRunes]) + "\n…truncated"
}
