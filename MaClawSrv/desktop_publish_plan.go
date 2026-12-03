package main

import (
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"regexp"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// A publish task runs a fixed plan. Its phase follows from where the run is
// (the publish record, the editor page) and each phase allows a fixed set of
// actions; anything else is refused with the phase's named next step. This
// replaces the per-symptom guards (hand publish, prepublish detours,
// screenshots, after-verify checks) with one table.
type desktopPublishPhase string

const (
	phaseResearch   desktopPublishPhase = "research"   // pick and read the source, prepare text and pictures
	phaseCompose    desktopPublishPhase = "compose"    // editor open: only the publish action goes in
	phaseSubmitted  desktopPublishPhase = "submitted"  // submit went out, no read-back yet
	phaseLive       desktopPublishPhase = "live"       // verified: answer with the link
	phaseIncomplete desktopPublishPhase = "incomplete" // live but missing parts the run could not put back
)

func allow(a ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	return m
}

var desktopPublishPlan = map[desktopPublishPhase]struct {
	allowed map[string]bool
	next    string
}{
	// open_screen is required before navigate/probe/publish (BOT_SCREEN_CLOSED).
	// Leaving it off the list made Bot 2 run_5d1e7700 (2026-11-14) refuse the
	// only call that could open the screen, then fail every publish as
	// "the desktop will not start".
	phaseResearch: {allow("probe", "script", "navigate", "bash", "job_status", "job_list", "file_read", "file_write", "file_edit", "file_list", "skill_list", "skill_run", "cap_list", "cap_skill", "cap_mcp", "wait", "request_takeover", "publish", "check_inbox", "batch", "app_open", "open_screen"),
		"call action=open_screen once, then read pages as text (probe/script/fetch with bash), prepare the title, the full body with [[img:N]] anchors and the picture files in this run's scratch folder ($TMPDIR in bash), then call action=publish"},
	phaseCompose: {allow("bash", "job_status", "job_list", "file_read", "file_write", "file_edit", "file_list", "navigate", "probe", "request_takeover", "publish", "app_open", "open_screen"),
		"if the screen is closed, call action=open_screen once. The editor is open: put everything in with action=publish (title=, body=, files=, verify_url=); it uploads, fills, submits and reads the post back"},
	phaseSubmitted: {allow("probe", "navigate", "open_screen", "wait", "publish"),
		"the submit was clicked but not confirmed: first use action=publish with check_posted=true and verify_url for a read-only list check. Only after that negative check may one repair retry use retry_unconfirmed=true; to continue another requested site, pass that site's editor_url explicitly. Never report the post as published without proof"},
	phaseLive:       {allow(), "the post is published and verified: give the final answer now with the link"},
	phaseIncomplete: {allow(), "the post is live but incomplete: give the final answer now with the link and say exactly what is missing"},
}

// desktopPublishPhaseOf derives the phase of a publish task.
func desktopPublishPhaseOf(rec desktopPublishRecord, hasRec bool, url string) desktopPublishPhase {
	if hasRec {
		switch rec.State {
		case browser.PublishLive:
			return phaseLive
		case browser.PublishLiveIncomplete:
			return phaseIncomplete
		case browser.PublishSubmitted:
			return phaseSubmitted
		}
	}
	if desktopEditURLRe.MatchString(strings.SplitN(url, "?", 2)[0]) {
		return phaseCompose
	}
	return phaseResearch
}

// desktopPublishPlanCheck refuses an action the current phase does not allow.
// A batch is checked step by step; a click on the publish button by script
// counts as a hand publish in every phase.
func desktopPublishPlanCheck(phase desktopPublishPhase, action string, args map[string]any) error {
	// Handing the person a file is never a plan step to refuse: a deliverable
	// blocked here leaves the file on the desktop and the bot handing it to
	// another bot instead. Whether a publish task may attach a file at all is
	// desktopUnaskedFileCheck's and desktopAfterPublishDeliverCheck's call.
	if action == "deliver" || action == "job_status" || action == "job_list" {
		return nil
	}
	if action == "finish" && (phase == phaseSubmitted || phase == phaseLive || phase == phaseIncomplete) {
		return nil
	}
	// An action name that is no action at all (Bot 1 step 44, Nov 11: the
	// whole shell command sent as action=) is not a phase question: the
	// refusal named the command "not part of this phase" and the model could
	// not tell what was wrong. Say what it is instead.
	if action != "" && action != "batch" && !desktopActionAllowed(action) {
		return desktopUnknownActionError(action)
	}
	pl := desktopPublishPlan[phase]
	if action == "batch" {
		if !pl.allowed["batch"] {
			return desktopPlanRefusal(phase, action)
		}
		if steps, ok := args["plan"].([]any); ok {
			for _, s := range steps {
				if m, ok := s.(map[string]any); ok {
					if err := desktopPublishPlanCheck(phase, desktopArg(m, "action"), m); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if !pl.allowed[action] {
		return desktopPlanRefusal(phase, action)
	}
	if phase == phaseSubmitted && action == "publish" && !desktopArgBool(args, "check_posted") && !desktopArgBool(args, "retry_unconfirmed") && desktopArg(args, "editor_url") == "" && desktopArg(args, "draft_url") == "" {
		return desktopPlanRefusal(phase, "blind publish retry")
	}
	if action == "script" || action == "click" {
		t := desktopArgsText(args)
		if desktopPublishButtonRe.MatchString(strings.ReplaceAll(t, `\"`, `"`)) && strings.Contains(strings.ToLower(t), "click") {
			return desktopPlanRefusal(phase, "click publish by hand")
		}
	}
	return nil
}

func desktopPlanRefusal(phase desktopPublishPhase, action string) error {
	pl := desktopPublishPlan[phase]
	if promptparts.Enabled() && len(pl.allowed) == 0 {
		// A finished phase: facts only, the bot words the final answer.
		return fmt.Errorf("refused: publish_plan(%s) — %s", phase, promptparts.Fact("REFUSED", "reason", "publish_plan", "phase", string(phase), "action", action, "next_allowed", "final_answer"))
	}
	return fmt.Errorf("refused: publish_plan(%s) — %s is not part of this phase. Next: %s", phase, action, pl.next)
}

// desktopShellLikeRe: an action value that is really a shell command.
var desktopShellLikeRe = regexp.MustCompile(`\s|^(cd|python3?|bash|sh|ls|cat|curl|wget|pip3?|convert|ffmpeg|import)$|[|;&<>=/]`)

// desktopUnknownActionError names an action value that is no desktop action,
// and the fix when it is a shell command put in the action field.
func desktopUnknownActionError(action string) error {
	if desktopShellLikeRe.MatchString(action) {
		return fmt.Errorf("invalid desktop call: action=%q is a shell command, not an action. Call action=bash with command=<that command>", desktopRuneHead(action, 60))
	}
	return fmt.Errorf("desktop action must be %s", strings.Join(desktopExecuteActions, ", "))
}
