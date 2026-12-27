package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/plugin/spec"
)

const pluginAuthorSpecMarker = "[plugin-author-spec]"

// sealCodingSystemPrompt appends the public authoring spec for this expert's
// own task, then the coding plugin grants, and caches that text. A cache hit
// passes through here so a rebuilt prompt replays accepted grants and does
// not repeat the spec.
func (c *codingSubAgentCallbacks) sealCodingSystemPrompt(prompt string) string {
	prompt = appendPluginAuthorSpec(c, prompt)
	key := ""
	if c != nil && c.subagent != nil && c.subagent.loopCtx != nil {
		key = strings.TrimSpace(c.subagent.loopCtx.ID)
		if key == "" {
			key = strings.TrimSpace(c.subagent.loopCtx.UserID)
		}
	}
	prompt = appendPluginPromptGrantsForCoding(prompt, key)
	lang := c.codingResponseLanguage()
	prompt = agent.AppendResponseLanguageRules(prompt, lang)
	if c != nil {
		c.cachedSystemPrompt = prompt
		c.cachedAdvisorState = c.codingAdvisorOfferedInPromptAndTools()
		c.cachedResponseLanguage = lang
	}
	return prompt
}

func appendPluginAuthorSpec(c *codingSubAgentCallbacks, prompt string) string {
	if strings.Contains(prompt, pluginAuthorSpecMarker) {
		return prompt
	}
	if !pluginAuthorTurn(c) {
		return prompt
	}
	body := string(spec.Markdown)
	if hub := pluginAuthorHubURL(c); hub != "" {
		body = strings.ReplaceAll(body, "{HubURL}", hub)
	}
	return prompt + "\n\n" + pluginAuthorSpecMarker + "\n" + body
}

// pluginAuthorTurn is true only when this loop's user id and the task record
// that user id names are both the builtin plugin-author expert. A workbench
// flag, a coding tag, or the project-owner path does not qualify.
func pluginAuthorTurn(c *codingSubAgentCallbacks) bool {
	if c == nil || c.subagent == nil || c.subagent.loopCtx == nil {
		return false
	}
	userID := c.subagent.loopCtx.UserID
	if expertIDFromUserID(userID) != builtinPluginAuthorExpertID {
		return false
	}
	app := (*App)(nil)
	if c.subagent.handler != nil {
		app = c.subagent.handler.app
	}
	if app == nil {
		return false
	}
	taskPath := projectPathFromExpertTaskUserID(userID)
	if taskPath == "" {
		return false
	}
	return app.expertIDForTaskPath(taskPath) == builtinPluginAuthorExpertID
}

func pluginAuthorHubURL(c *codingSubAgentCallbacks) string {
	app := (*App)(nil)
	if c != nil && c.subagent != nil && c.subagent.handler != nil {
		app = c.subagent.handler.app
	}
	return strings.TrimRight(strings.TrimSpace(pluginHostConfig(app).RemoteHubURL), "/")
}
