package guiapp

import (
	"math"
	"sort"
	"strings"
)

const promptSkillIndexLimit = 40

func promptSkillIndexEntries(skills []NLSkillDefinition, limit int) []NLSkillDefinition {
	if limit <= 0 || len(skills) == 0 {
		return nil
	}

	active := make([]NLSkillDefinition, 0, len(skills))
	for _, s := range skills {
		if normalizeSkillEntryStatus(s.Status) != skillEntryStatusActive {
			continue
		}
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		// This index is the runnable manage_skill list. A host procedure and
		// an imported agent-guided workflow are executed with host file tools,
		// so they stay out. A shell browser skill that is not that procedure
		// stays out because its command would open a separate browser.
		if skillDefinitionGuidesAgent(s) || s.ExecutionClass == "agent_guided_workflow" {
			continue
		}
		if isShellBrowserAutomationSkill(s) {
			continue
		}
		active = append(active, s)
	}

	sort.SliceStable(active, func(i, j int) bool {
		left := active[i]
		right := active[j]
		if left.UsageCount != right.UsageCount {
			return left.UsageCount > right.UsageCount
		}
		leftRate := left.SuccessRate
		if math.IsNaN(leftRate) {
			leftRate = -1
		}
		rightRate := right.SuccessRate
		if math.IsNaN(rightRate) {
			rightRate = -1
		}
		if leftRate != rightRate {
			return leftRate > rightRate
		}
		if left.LastUsedAt != nil && right.LastUsedAt != nil && !left.LastUsedAt.Equal(*right.LastUsedAt) {
			return left.LastUsedAt.After(*right.LastUsedAt)
		}
		if left.LastUsedAt != nil && right.LastUsedAt == nil {
			return true
		}
		if left.LastUsedAt == nil && right.LastUsedAt != nil {
			return false
		}
		if leftLower, rightLower := strings.ToLower(left.Name), strings.ToLower(right.Name); leftLower != rightLower {
			return leftLower < rightLower
		}
		return left.Name < right.Name
	})

	if len(active) > limit {
		active = active[:limit]
	}
	return active
}
