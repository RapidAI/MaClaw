package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// skillExecutorProvider adapts SkillExecutor to the tool.SkillProvider interface,
// enabling skill-aware tool routing (BM25 matching + enrichRunSkillDescription).
type skillExecutorProvider struct {
	executor *SkillExecutor
}

func (p *skillExecutorProvider) ListActiveSkills() []tool.SkillSummary {
	if p == nil || p.executor == nil {
		return nil
	}
	skills := p.executor.List()
	var out []tool.SkillSummary
	for _, s := range skills {
		// Empty/unknown status is runnable (same contract as StartRunForOwner).
		// staged / needs_review / disabled / needs_setup must not enter BM25 skill routing
		// (prevents broken Hub wget/curl skills from crowding out paper_pdf_translator
		// or built-in download_file).
		switch normalizeSkillEntryStatus(s.Status) {
		case skillEntryStatusActive, skillEntryStatusUnknown:
		default:
			continue
		}
		// A host procedure and an imported agent-guided workflow are executed
		// with host file tools. This index routes a runnable skill. A shell
		// browser skill that is not that procedure stays out because its
		// command would open a separate browser.
		if skillDefinitionGuidesAgent(s) || isShellBrowserAutomationSkill(s) {
			continue
		}
		// MaClaw App-only packages are installable containers, not directly
		// runnable skills. Keeping them out of this index prevents the agent from
		// selecting a container that the runner must correctly reject.
		if skill.IsKnowledgeSkillType(s.Type) || skill.IsInstructionOnlySkillType(s.Type) {
			continue
		}
		if strings.TrimSpace(s.Description) == "" && len(s.Triggers) == 0 {
			continue
		}
		out = append(out, tool.SkillSummary{
			Name:                s.Name,
			Triggers:            s.Triggers,
			Description:         s.Description,
			Capabilities:        s.Capabilities,
			RequiresTools:       s.RequiresTools,
			FallbackForTools:    s.FallbackForTools,
			RequiresToolsets:    s.RequiresToolsets,
			FallbackForToolsets: s.FallbackForToolsets,
		})
	}
	return out
}
