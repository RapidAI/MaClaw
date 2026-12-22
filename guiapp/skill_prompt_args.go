package guiapp

import (
	"sort"
	"strconv"
	"strings"
)

// maxRequiredArgHintArgs bounds the argument hint appended to a skill line in
// the system prompt. Every registered skill is rendered into every agent
// prompt, so the hint stays short.
const maxRequiredArgHintArgs = 4

// requiredSkillArgHintClip is how much of one argument's description the
// hint keeps. A learned parameter says what to supply and where it goes;
// the first part is the one the caller needs.
const requiredSkillArgHintClip = 48

// requiredSkillArgHint names the arguments a skill cannot run without, with
// what to supply for each. The prompt lists a runnable skill as
// "name: description"; a learned skill whose contract is path_1 and url_1
// gave the model nothing to fill manage_skill args with, so the skill was
// listed and never called correctly. Empty for a skill that runs unattended.
func requiredSkillArgHint(s NLSkillDefinition) string {
	if len(s.RequiredArgs) == 0 {
		return ""
	}
	descriptions := map[string]string{}
	for _, param := range s.Params {
		name := strings.ToLower(strings.TrimSpace(param.Name))
		if name == "" {
			continue
		}
		if _, seen := descriptions[name]; !seen {
			descriptions[name] = strings.TrimSpace(param.Description)
		}
	}
	names := make([]string, 0, len(s.RequiredArgs))
	seen := make(map[string]bool, len(s.RequiredArgs))
	for _, name := range s.RequiredArgs {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		part := name
		if description := clipRunes(descriptions[strings.ToLower(name)], requiredSkillArgHintClip); description != "" {
			part += "（" + description + "）"
		}
		parts = append(parts, part)
	}
	if len(parts) > maxRequiredArgHintArgs {
		rest := len(parts) - maxRequiredArgHintArgs
		parts = append(parts[:maxRequiredArgHintArgs], "…等"+strconv.Itoa(rest)+"个")
	}
	return strings.Join(parts, "、")
}
