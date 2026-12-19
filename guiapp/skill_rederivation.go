package guiapp

import (
	"log"
	"strings"
	"time"

	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
)

// recordLearnedSkillRederivation notes that a later successful session
// re-derived a procedure an installed skill already covers, without that
// skill having been run. It is the signal the learning loop used to throw
// away: a similar trajectory only logged "existing skill is better, skipping
// iteration" and neither updated nor created anything, so a skill the agent
// kept re-deriving by hand looked exactly as unused as one nobody needs.
//
// The counter is runtime registry state and is persisted through the same
// guarded path as the usage counters: serialized with installs and lifecycle
// transitions, and skipped when the compensation queue cannot prove that a
// prior mutation is safe. It never changes the definition or the status.
func (a *App) recordLearnedSkillRederivation(skillName string) bool {
	if a == nil || a.skillExecutor == nil || strings.TrimSpace(skillName) == "" {
		return false
	}
	recorded := false
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	a.installMutex.Lock()
	if err := cskill.CheckEvolutionCompensationQueue(); err != nil {
		log.Printf("[skill-auto-summary] skip re-derivation persistence: evolution compensation queue unavailable: %v", err)
		a.installMutex.Unlock()
		return false
	}
	a.skillExecutor.skillListMutateMu.Lock()
	skills := a.skillExecutor.loadSkills()
	for i := range skills {
		if !skills[i].MatchesName(skillName) {
			continue
		}
		if err := ensureSkillEvolutionMutationAdmission(a, skills[i].Name); err != nil {
			log.Printf("[skill-auto-summary] skip re-derivation persistence for %s: %v", skills[i].Name, err)
			break
		}
		skills[i].RederivedCount++
		skills[i].LastRederivedAt = time.Now().Format(time.RFC3339)
		if err := a.skillExecutor.saveSkills(skills); err != nil {
			log.Printf("[skill-auto-summary] persist re-derivation for %q failed: %v", skillName, err)
			break
		}
		log.Printf("[skill-auto-summary] skill %q re-derived from a later session: rederived=%d (definition unchanged)",
			skills[i].Name, skills[i].RederivedCount)
		recorded = true
		break
	}
	a.skillExecutor.skillListMutateMu.Unlock()
	a.installMutex.Unlock()
	return recorded
}
