package guiapp

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// cuScriptDescription is shown to the model in the tool catalog.
//
// The point of the tool is turn count. A click, a type and a key press used
// to be three model turns and three round trips through the desktop; one
// script is one call. Every action still goes through the same handler the
// single-action tools use, so the pause, stop, target-app, secure-window,
// checkout and secret refusals all still apply.
const cuScriptDescription = "Run several Computer Use actions in one tool call. " +
	"One action per line, written as \"action key=value\": " +
	"\"click ref=e3\", \"type ref=e3 text=\"hello world\"\", \"key enter\", " +
	"\"scroll ref=e1 delta_y=3\", \"select ref=e2\", \"scroll_into_view ref=e2\", " +
	"\"drag from_ref=e1 to_ref=e2\", \"wait ms=500\", \"wait stable=true\", " +
	"\"focus window=\"Notepad\"\", \"find query=\"save\". " +
	"Allowed actions: " + "click, drag, find, focus, key, scroll, scroll_into_view, select, type, wait. " +
	"Each action passes the same checks as the single-action tools and spends the same step budget. " +
	"The script stops at the first refusal and reports which action failed."

const (
	// cuScriptMaxSteps keeps one call from turning into an unattended run.
	cuScriptMaxSteps = 24
	// cuScriptMaxChars keeps the program small enough to read in one look.
	cuScriptMaxChars = 8000
)

// computerUseRefreshSuppressed turns off the per-action screenshot crop
// while a script runs. One crop per action would cost a screenshot and an
// OCR pass per line; the script takes one crop at the end instead.
//
// The switch lives on the session, not on the process: a script in one
// chat tab must not take the crop away from another tab.
func cuRefreshSuppressedForSession() bool {
	sess := cuSessionForOwner(computerUseCallOwner())
	if sess == nil {
		return false
	}
	return sess.RefreshSuppressed()
}

// computerUseScriptHandlers replaces the handler of one action. It is a
// test seam: production leaves it nil and every action runs through the
// tool handler the single-action tools use.
var computerUseScriptHandlers map[string]func(map[string]interface{}) string

// cuHandleScript serves computer_script.
func cuHandleScript(args map[string]interface{}) string {
	if msg := cuGuardDisabled("computer_script"); msg != "" {
		return msg
	}
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	// One script is one chat action on this screen. Hold the occupant for
	// the whole run so an MBot cannot take the screen between two lines.
	if release, busy := cuLeaseScreenForInput("computer_script"); busy != "" {
		return busy
	} else {
		defer release()
	}
	src := guiStrArg(args, "steps", "")
	if strings.TrimSpace(src) == "" {
		src = guiStrArg(args, "script", "")
	}
	if strings.TrimSpace(src) == "" {
		return "computer_script: missing steps. One action per line, e.g. click ref=e3 then type ref=e3 text=\"hi\"."
	}
	if len(src) > cuScriptMaxChars {
		return fmt.Sprintf("computer_script: the script is %d characters, over the %d limit. Split it.", len(src), cuScriptMaxChars)
	}
	stopOnError := true
	if v, ok := args["stop_on_error"].(bool); ok {
		stopOnError = v
	}
	steps, err := computeruse.ParseScript(src)
	if err != nil {
		return "computer_script: " + err.Error()
	}
	if len(steps) == 0 {
		return "computer_script: the script has no actions."
	}
	if len(steps) > cuScriptMaxSteps {
		return fmt.Sprintf("computer_script: %d actions is over the limit of %d. Split it into shorter scripts.", len(steps), cuScriptMaxSteps)
	}
	sess := cuSession()
	body, ran, okCount := cuScriptRun(steps, sess, stopOnError)
	refused := ran - okCount
	summary := fmt.Sprintf("computer_script: %d action(s), %d ok, %d refused", ran, okCount, refused)
	if body != "" {
		summary += "\n" + body
	}
	if refused > 0 {
		summary += "\nFix the refused action and run the rest as a new script. The steps before it already happened."
	}
	return cuFinishAction(summary)
}

// cuScriptRun executes the steps and returns the transcript body.
func cuScriptRun(steps []computeruse.ScriptStep, sess *computeruse.Session, stopOnError bool) (body string, ran int, okCount int) {
	sess.SetRefreshSuppressed(true)
	defer sess.SetRefreshSuppressed(false)

	var b strings.Builder
	for i, step := range steps {
		handler, stepArgs, err := cuScriptStepTarget(step)
		if err == nil {
			if override, ok := computerUseScriptHandlers[step.Verb]; ok && override != nil {
				handler = override
			}
		}
		if err != nil {
			ran++
			fmt.Fprintf(&b, "%d %s -> refused: %v\n", i+1, step.Describe(), err)
			if stopOnError {
				break
			}
			continue
		}
		before := len(sess.Audit())
		out := handler(stepArgs)
		records := sess.Audit()
		if before > len(records) {
			before = len(records)
		}
		ran++
		ok, reason := cuScriptClassify(step, out, records[before:])
		if ok {
			okCount++
			if reason != "" {
				fmt.Fprintf(&b, "%d %s -> ok: %s\n", i+1, step.Describe(), reason)
			} else {
				fmt.Fprintf(&b, "%d %s -> ok\n", i+1, step.Describe())
			}
			continue
		}
		fmt.Fprintf(&b, "%d %s -> refused: %s\n", i+1, step.Describe(), reason)
		if stopOnError {
			break
		}
	}
	return b.String(), ran, okCount
}

// cuScriptStepTarget maps one script line onto an existing tool handler.
func cuScriptStepTarget(step computeruse.ScriptStep) (func(map[string]interface{}) string, map[string]interface{}, error) {
	args := map[string]interface{}{}
	// Only key takes a bare argument. Anything else has to name it, so a
	// misplaced word cannot become an argument nobody read.
	if len(step.Positional) > 0 && step.Verb != "key" {
		return nil, nil, fmt.Errorf("the %s action does not take a bare argument", step.Verb)
	}
	if err := computeruse.UnknownArgError(step.Verb, step.Args); err != nil {
		return nil, nil, err
	}
	switch step.Verb {
	case "click":
		for _, key := range []string{"ref", "target", "button"} {
			if v, ok := step.Args[key]; ok {
				args[key] = v
			}
		}
		for _, key := range []string{"x", "y", "count"} {
			if v, ok := step.Args[key]; ok {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil {
					return nil, nil, fmt.Errorf("%s must be a number, got %q", key, v)
				}
				args[key] = n
			}
		}
		return cuHandleClick, args, nil
	case "type":
		text, ok := step.Args["text"]
		if !ok {
			return nil, nil, fmt.Errorf("type needs text=..., for example type ref=e3 text=\"hello\"")
		}
		args["text"] = text
		if v, ok := step.Args["ref"]; ok {
			args["ref"] = v
		}
		return cuHandleType, args, nil
	case "key":
		keys := strings.TrimSpace(step.Args["keys"])
		if keys == "" && len(step.Positional) == 1 {
			keys = strings.TrimSpace(step.Positional[0])
		}
		if keys == "" {
			return nil, nil, fmt.Errorf("key needs a key combo, for example key enter")
		}
		if len(step.Positional) > 1 {
			return nil, nil, fmt.Errorf("key takes one key combo, got %d", len(step.Positional))
		}
		args["keys"] = keys
		return cuHandleKey, args, nil
	case "scroll":
		if v, ok := step.Args["ref"]; ok {
			args["ref"] = v
		}
		for _, key := range []string{"x", "y", "delta_x", "delta_y"} {
			if v, ok := step.Args[key]; ok {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil {
					return nil, nil, fmt.Errorf("%s must be a number, got %q", key, v)
				}
				args[key] = n
			}
		}
		return cuHandleScroll, args, nil
	case "select":
		ref, ok := step.Args["ref"]
		if !ok || strings.TrimSpace(ref) == "" {
			return nil, nil, fmt.Errorf("select needs ref=..., for example select ref=e2")
		}
		args["ref"] = ref
		return cuHandleSelect, args, nil
	case "scroll_into_view":
		ref, ok := step.Args["ref"]
		if !ok || strings.TrimSpace(ref) == "" {
			return nil, nil, fmt.Errorf("scroll_into_view needs ref=..., for example scroll_into_view ref=e2")
		}
		args["ref"] = ref
		return cuHandleScrollIntoView, args, nil
	case "drag":
		for _, key := range []string{"from_ref", "to_ref"} {
			if v, ok := step.Args[key]; ok {
				args[key] = v
			}
		}
		for _, key := range []string{"from_x", "from_y", "to_x", "to_y"} {
			if v, ok := step.Args[key]; ok {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil {
					return nil, nil, fmt.Errorf("%s must be a number, got %q", key, v)
				}
				args[key] = n
			}
		}
		return cuHandleDrag, args, nil
	case "wait":
		if v, ok := step.Args["ms"]; ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, nil, fmt.Errorf("ms must be a number, got %q", v)
			}
			args["ms"] = n
		}
		if v, ok := step.Args["timeout_ms"]; ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, nil, fmt.Errorf("timeout_ms must be a number, got %q", v)
			}
			args["timeout_ms"] = n
		}
		if v, ok := step.Args["stable"]; ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "1", "yes":
				args["stable"] = true
			case "false", "0", "no":
				args["stable"] = false
			default:
				return nil, nil, fmt.Errorf("stable must be true or false, got %q", v)
			}
		}
		return cuHandleWait, args, nil
	case "focus":
		// Match the single-action tool: an exact id wins over a title
		// substring when a model passes both.
		if id, ok := step.Args["id"]; ok && strings.TrimSpace(id) != "" {
			args["id"] = id
			return cuHandleFocus, args, nil
		}
		window, ok := step.Args["window"]
		if !ok || strings.TrimSpace(window) == "" {
			return nil, nil, fmt.Errorf("focus needs window=... or id=..., for example focus window=\"Notepad\"")
		}
		args["window"] = window
		return cuHandleFocus, args, nil
	case "find":
		query, ok := step.Args["query"]
		if !ok || strings.TrimSpace(query) == "" {
			return nil, nil, fmt.Errorf("find needs query=..., for example find query=\"save\"")
		}
		args["query"] = query
		if v, ok := step.Args["window"]; ok {
			args["window"] = v
		}
		if v, ok := step.Args["limit"]; ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, nil, fmt.Errorf("limit must be a number, got %q", v)
			}
			args["limit"] = n
		}
		return cuHandleFind, args, nil
	}
	return nil, nil, fmt.Errorf("unknown action %q", step.Verb)
}

// cuScriptClassify reads one step's outcome.
//
// The session audit is authoritative: a handler that recorded the action
// knows whether it worked. A handler that records nothing (wait) is judged
// by its wording, and that wording has to be unambiguous — "blocked" and
// "failed" mark a refusal, and a plain sentence is a success.
func cuScriptClassify(step computeruse.ScriptStep, out string, records []computeruse.ActionRecord) (bool, string) {
	first := cuScriptFirstLine(out)
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Action != step.Verb {
			continue
		}
		if !records[i].OK {
			reason := strings.TrimSpace(records[i].Error)
			if reason == "" {
				reason, _ = cuScriptFailureText(step, first)
			}
			return false, reason
		}
		return true, first
	}
	if reason, failed := cuScriptFailureText(step, first); failed {
		return false, reason
	}
	return true, first
}

// cuScriptFailureText reads a refusal out of the handler's first line.
func cuScriptFailureText(step computeruse.ScriptStep, first string) (string, bool) {
	first = strings.TrimSpace(first)
	low := strings.ToLower(first)
	for _, marker := range []string{
		"computer_" + step.Verb + " blocked",
		"computer_" + step.Verb + " failed",
		"computer_" + step.Verb + ":",
	} {
		if !strings.HasPrefix(low, marker) {
			continue
		}
		rest := ""
		if len(first) > len(marker) {
			rest = strings.TrimSpace(first[len(marker):])
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
		if rest == "" {
			rest = first
		}
		return rest, true
	}
	return "", false
}

// cuScriptFirstLine keeps the first line of a handler result.
func cuScriptFirstLine(out string) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return ""
	}
	if idx := strings.IndexByte(out, '\n'); idx >= 0 {
		return strings.TrimSpace(out[:idx])
	}
	return out
}
