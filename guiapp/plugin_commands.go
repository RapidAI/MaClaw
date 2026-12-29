package guiapp

import (
	"context"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

// pluginCommandTransport bridges running go_module slash commands into IM command dispatch.
type pluginCommandTransport interface {
	LiveCommands() []plugin.LiveCommand
	FindCommand(rawName string) (plugin.LiveCommand, bool)
	RunCommand(ctx context.Context, pluginID, cmdName, rawInput, sessionID, workspace string) (plugin.ProtocolMessage, error)
}

var pluginCommandRunner pluginCommandTransport

// pluginInjectedContexts stores FIFO model-visible contexts queued by
// session.context-granted plugins via host.InjectContext.
var (
	pluginInjectedMu       sync.Mutex
	pluginInjectedContexts = map[string][]string{}
)

const (
	pluginInjectedMaxSessions   = 256
	pluginInjectedMaxPerSession = 8
	pluginInjectedMaxBytes      = 8 * 1024
)

func queuePluginInjectedContext(pluginName, sessionID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	key := strings.TrimSpace(sessionID)
	if key == "" {
		key = "_global"
	}
	entry := "[" + pluginName + "] " + text
	pluginInjectedMu.Lock()
	defer pluginInjectedMu.Unlock()
	if _, exists := pluginInjectedContexts[key]; !exists && len(pluginInjectedContexts) >= pluginInjectedMaxSessions {
		for existingKey := range pluginInjectedContexts {
			if existingKey == "_global" {
				continue
			}
			delete(pluginInjectedContexts, existingKey)
			break
		}
	}
	list := pluginInjectedContexts[key]
	total := len(entry)
	for _, existing := range list {
		total += len(existing)
	}
	for len(list) >= pluginInjectedMaxPerSession || (len(list) > 0 && total > pluginInjectedMaxBytes) {
		total -= len(list[0])
		list = list[1:]
	}
	pluginInjectedContexts[key] = append(list, entry)
	return nil
}

func consumePluginInjectedContext(sessionID string) string {
	key := strings.TrimSpace(sessionID)
	pluginInjectedMu.Lock()
	var parts []string
	if key != "" && len(pluginInjectedContexts[key]) > 0 {
		parts = append(parts, pluginInjectedContexts[key]...)
		delete(pluginInjectedContexts, key)
	}
	if len(pluginInjectedContexts["_global"]) > 0 {
		parts = append(parts, pluginInjectedContexts["_global"]...)
		delete(pluginInjectedContexts, "_global")
	}
	pluginInjectedMu.Unlock()
	if len(parts) == 0 {
		return ""
	}
	return "\n" + strings.Join(parts, "\n")
}

func resetPluginInjectedContextsForTest() {
	pluginInjectedMu.Lock()
	pluginInjectedContexts = map[string][]string{}
	pluginInjectedMu.Unlock()
}

// parsePluginSlashCommand splits "/cmd arg1 arg2" into ("cmd", "arg1 arg2", true).
func parsePluginSlashCommand(trimmed string) (string, string, bool) {
	trimmed = strings.TrimSpace(trimmed)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	rest := trimmed[1:]
	if rest == "" {
		return "", "", false
	}
	idx := strings.IndexAny(rest, " \t\r\n")
	if idx < 0 {
		return strings.ToLower(strings.TrimSpace(rest)), "", true
	}
	cmd := strings.ToLower(strings.TrimSpace(rest[:idx]))
	rawInput := strings.TrimSpace(rest[idx+1:])
	if cmd == "" {
		return "", "", false
	}
	return cmd, rawInput, true
}

// tryDispatchPluginSlashCommand resolves and executes a plugin-registered slash command
// when no built-in host command matched. Built-in host commands always take precedence.
func (h *IMMessageHandler) tryDispatchPluginSlashCommand(msg IMUserMessage, trimmed string, providedLoopCtx *LoopContext) (*IMAgentResponse, bool) {
	runner := pluginCommandRunner
	if runner == nil {
		return nil, false
	}
	cmdToken, rawInput, ok := parsePluginSlashCommand(trimmed)
	if !ok {
		return nil, false
	}
	item, found := runner.FindCommand(cmdToken)
	if !found {
		return nil, false
	}
	if providedLoopCtx != nil && providedLoopCtx.LansengerGroupPermissions != nil {
		return &IMAgentResponse{Text: localizedLansengerGroupCommandRestrictedMessage(h.imCommandResponseLang(msg.Lang))}, true
	}
	workspace := ""
	if h != nil {
		workspace = projectPathFromUserID(msg.UserID)
		if workspace == "" && h.app != nil {
			workspace = goModuleProjectPath(h.app.PeekConfig())
		}
	}
	cmdCtx := context.Background()
	if providedLoopCtx != nil {
		var cancel context.CancelFunc
		cmdCtx, cancel = providedLoopCtx.Context()
		defer cancel()
	}
	resp, err := runner.RunCommand(cmdCtx, item.PluginID, item.Command.Name, rawInput, msg.UserID, workspace)
	if err != nil {
		return &IMAgentResponse{Error: "plugin command failed: " + err.Error()}, true
	}
	if !resp.OK {
		errText := strings.TrimSpace(resp.Error)
		if errText == "" {
			errText = "plugin command failed"
		}
		return &IMAgentResponse{Error: errText}, true
	}
	return &IMAgentResponse{Text: resp.Text}, true
}

// ListGoPluginCommands returns every live slash command registered by running go_module plugins.
func (a *App) ListGoPluginCommands() []plugin.LiveCommand {
	if a != nil && a.pluginSupervisor() != nil {
		return a.pluginSupervisor().LiveCommands()
	}
	if pluginCommandRunner != nil {
		return pluginCommandRunner.LiveCommands()
	}
	return nil
}
