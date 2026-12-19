package plugin

import (
	"os"
	"strings"

	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// scrubbedPluginEnv builds the child environment for the legacy script and
// local_mcp adapters. It delegates to the shared MCP ChildEnv policy: host
// secrets such as API keys are never inherited (only the runtime allowlist
// plus explicit config env reach the child), and env keys the policy reserves
// for runtime safety (PATH, NODE_OPTIONS, LD_PRELOAD, PYTHONPATH, ...) or
// malformed entries are dropped instead of injecting a loader or replacing
// the inherited PATH. GOMAXPROCS=1 stays the default unless the plugin config
// sets it explicitly.
func scrubbedPluginEnv(extra map[string]string) []string {
	return withPluginGOMAXPROCS(mcputil.ChildEnv(os.Environ(), extra))
}

// pluginChildCommand resolves a local_mcp plugin command the way the other
// local MCP spawners do (logon-Path aware) and builds the child environment
// with the shared minimal environment policy. ProgramCommand's prepended
// logon-Path directory stays in the returned PATH; the plugin GOMAXPROCS
// default is preserved.
func pluginChildCommand(command string, extra map[string]string) (bin string, env []string) {
	bin, env = coretool.ProgramCommand(command, mcputil.ChildEnv(os.Environ(), extra), nil)
	return bin, withPluginGOMAXPROCS(env)
}

// withPluginGOMAXPROCS prepends the legacy plugin default GOMAXPROCS=1 when
// the environment does not already set GOMAXPROCS (explicit config wins).
func withPluginGOMAXPROCS(env []string) []string {
	for _, entry := range env {
		if key, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "GOMAXPROCS") {
			return env
		}
	}
	return append([]string{"GOMAXPROCS=1"}, env...)
}
