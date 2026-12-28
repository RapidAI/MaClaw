package main

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// desktopTeamPrompt is the roster and desktop topology Hub writes into the
// instance metadata. It replaces the older shared-desktop assumption: a
// Linux desktop bot, an Android redroid bot and a GUI-hosted local bot do
// not see the same files just because they belong to one account.
func desktopTeamPrompt(request agentruntime.TurnRequest) string {
	general := "Bots of this account may use separate desktops or devices. Never assume a file path on your desktop exists on a teammate's desktop. "
	inst, ok := turnInstance(request)
	if !ok {
		return general
	}
	raw := strings.TrimSpace(inst.Metadata["hub_bot_team"])
	if raw == "" {
		return general
	}
	self := strings.TrimSpace(inst.Metadata["hub_bot_id"])
	var mine, collabs, others []string
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 6 {
			continue
		}
		id, name, primary, location, mode, kind := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
		if name == "" {
			name = id
		}
		label := name + " (" + kind + " " + mode
		if location == "local" {
			label = name + " (local device " + kind
		} else if location == "collab" {
			label = name + " (collaborative guest bot, id=" + id
		}
		if primary == "true" {
			label += ", primary"
		}
		if id == self {
			label += ", this bot"
		}
		label += ")"
		if id == self {
			mine = append(mine, label)
		} else if location == "collab" {
			collabs = append(collabs, label)
		} else {
			others = append(others, label)
		}
	}
	if len(mine) == 0 && len(collabs) == 0 && len(others) == 0 {
		return general
	}
	all := make([]string, 0, len(mine)+len(collabs)+len(others))
	all = append(all, mine...)
	all = append(all, collabs...)
	all = append(all, others...)
	if len(all) > 12 {
		all = append(all[:12], fmt.Sprintf("and %d more", len(all)-12))
	}
	return "Desktop topology of this account's bots: " + strings.Join(all, "; ") + ". Never assume a file path on your desktop exists on a teammate's desktop. "
}
