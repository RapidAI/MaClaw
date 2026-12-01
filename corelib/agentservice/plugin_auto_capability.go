package agentservice

import (
	"fmt"
	"strings"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// autoPluginCapabilityPrefix is the governed address of one installed
// go_module tool: x:plugin:<plugin-slug>:<tool-slug>. The namespace is
// "plugin", separate from "mcp", so the plugin ceiling does not widen MCP.
const autoPluginCapabilityPrefix = "x:plugin:"

// pluginEffectCeiling is the only effect class a go_module tool may declare.
// The host sets it on the plugin namespace. A plugin cannot publish a
// read-only or sensitive capability by naming one.
func pluginEffectCeiling() []coretool.EffectClass {
	return []coretool.EffectClass{coretool.EffectExternalEffect}
}

// AutoPluginCapabilityID is the planner address of one plugin tool. It is a
// pure function of the install id and the tool name the host listed.
func AutoPluginCapabilityID(pluginID, toolName string) (coretool.CapabilityID, error) {
	plugin := autoMCPSlugSegment(pluginID)
	tool := autoMCPSlugSegment(toolName)
	if plugin == "" || tool == "" {
		return "", fmt.Errorf("auto plugin capability requires plugin and tool identity")
	}
	return coretool.CapabilityID(autoPluginCapabilityPrefix + plugin + ":" + tool), nil
}

// AutoPluginCapabilityIDForBinding is AutoPluginCapabilityID without the error.
func AutoPluginCapabilityIDForBinding(pluginID, toolName string) coretool.CapabilityID {
	id, err := AutoPluginCapabilityID(pluginID, toolName)
	if err != nil {
		return ""
	}
	return id
}

func installedPluginToolSummary(id coretool.CapabilityID) string {
	rest := strings.TrimPrefix(string(id), autoPluginCapabilityPrefix)
	pluginID, toolName, ok := strings.Cut(rest, ":")
	if !ok || pluginID == "" || toolName == "" {
		return fmt.Sprintf("Installed plugin tool capability %s", id)
	}
	return fmt.Sprintf("Installed plugin tool %s from %s.", toolName, pluginID)
}

// InstalledPluginToolPromptSummary is the description the catalog renderer
// publishes for one plugin tool. Vendor description text does not enter it.
func InstalledPluginToolPromptSummary(pluginID, toolName string) string {
	id, err := AutoPluginCapabilityID(pluginID, toolName)
	if err != nil {
		return ""
	}
	return installedPluginToolSummary(id)
}
