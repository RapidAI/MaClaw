package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// installScriptHandlers replaces the action handlers for one test.
func installScriptHandlers(t *testing.T, handlers map[string]func(map[string]interface{}) string) {
	t.Helper()
	prev := computerUseScriptHandlers
	computerUseScriptHandlers = handlers
	t.Cleanup(func() { computerUseScriptHandlers = prev })
}

// countRefresh installs a refresh hook and counts the crops a call took.
func countRefresh(t *testing.T) *int {
	t.Helper()
	prev := computerUseAfterActionRefresh
	calls := 0
	computerUseAfterActionRefresh = func(prefix, window string) string {
		calls++
		return prefix + "\nrefresh"
	}
	t.Cleanup(func() { computerUseAfterActionRefresh = prev })
	return &calls
}

func TestComputerScriptRunsEveryActionInOneCall(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	var seen []string
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"click": func(args map[string]interface{}) string {
			seen = append(seen, "click:"+guiStrArg(args, "ref", ""))
			return cuFinishAction("clicked e3 via a11y")
		},
		"type": func(args map[string]interface{}) string {
			seen = append(seen, "type:"+guiStrArg(args, "text", ""))
			return cuFinishAction("typed chars=5 via pixel")
		},
	})
	refreshes := countRefresh(t)
	out := cuHandleScript(map[string]interface{}{"steps": "click ref=e3\ntype ref=e3 text=\"hi\""})
	if len(seen) != 2 || seen[0] != "click:e3" || seen[1] != "type:hi" {
		t.Fatalf("actions = %#v", seen)
	}
	if !strings.Contains(out, "2 action(s), 2 ok, 0 refused") {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(out, `1 click ref="e3" -> ok`) {
		t.Fatalf("transcript missing: %q", out)
	}
	// One crop for the whole script, not one per action.
	if *refreshes != 1 {
		t.Fatalf("the script must take one refresh, got %d", *refreshes)
	}
}

func TestComputerScriptStopsAtTheFirstRefusal(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	var seen []string
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"click": func(args map[string]interface{}) string {
			seen = append(seen, "click")
			return "computer_click blocked: refusing to interact with system/security UI"
		},
		"type": func(args map[string]interface{}) string {
			seen = append(seen, "type")
			return "typed chars=5 via pixel"
		},
	})
	countRefresh(t)
	out := cuHandleScript(map[string]interface{}{"steps": "click ref=e3\ntype ref=e3 text=\"hi\""})
	if len(seen) != 1 {
		t.Fatalf("the script must stop at the refusal, actions = %#v", seen)
	}
	if !strings.Contains(out, "1 action(s), 0 ok, 1 refused") {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(out, "refused: refusing to interact with system/security UI") {
		t.Fatalf("the refusal reason must reach the model: %q", out)
	}
}

func TestComputerScriptKeepsGoingWhenAsked(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	var seen []string
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"click": func(args map[string]interface{}) string {
			seen = append(seen, "click")
			return "computer_click blocked: refused"
		},
		"type": func(args map[string]interface{}) string {
			seen = append(seen, "type")
			return "typed chars=5 via pixel"
		},
	})
	countRefresh(t)
	out := cuHandleScript(map[string]interface{}{
		"steps":         "click ref=e3\ntype ref=e3 text=\"hi\"",
		"stop_on_error": false,
	})
	if len(seen) != 2 {
		t.Fatalf("both actions must run, actions = %#v", seen)
	}
	if !strings.Contains(out, "2 action(s), 1 ok, 1 refused") {
		t.Fatalf("out = %q", out)
	}
}

func TestScriptClassifyTreatsAWaitAsASuccess(t *testing.T) {
	// The wait handler reports a sleep in plain words. A script must not
	// read that as a refusal and stop on it.
	ok, reason := cuScriptClassify(computeruse.ScriptStep{Verb: "wait"}, "waited 10ms", nil)
	if !ok {
		t.Fatalf("a wait must be a success: %q", reason)
	}
	// A wait that never settled did fail.
	ok, reason = cuScriptClassify(computeruse.ScriptStep{Verb: "wait"}, "computer_wait failed: GUI not stable within 50ms", nil)
	if ok {
		t.Fatalf("a wait that never settled must be a failure: %q", reason)
	}
}

func TestComputerScriptDoesNotStopOnAWait(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	var seen []string
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"wait": func(args map[string]interface{}) string {
			seen = append(seen, "wait")
			return "waited 10ms"
		},
		"click": func(args map[string]interface{}) string {
			seen = append(seen, "click")
			return "clicked e3 via a11y"
		},
	})
	countRefresh(t)
	out := cuHandleScript(map[string]interface{}{"steps": "wait ms=10\nclick ref=e3"})
	if len(seen) != 2 {
		t.Fatalf("a wait must not stop the script: %#v", seen)
	}
	if !strings.Contains(out, "2 action(s), 2 ok, 0 refused") {
		t.Fatalf("out = %q", out)
	}
}

func TestCropSuppressionStaysInsideItsSession(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	prev := computerUseAfterActionRefresh
	calls := 0
	computerUseAfterActionRefresh = func(prefix, window string) string {
		calls++
		return prefix + "\nrefresh"
	}
	t.Cleanup(func() { computerUseAfterActionRefresh = prev })

	setComputerUseOwner("tab-a")
	sessA := cuSession()
	setComputerUseOwner("tab-b")
	sessB := cuSession()
	if sessA == sessB {
		t.Fatal("the two tabs must have their own sessions")
	}
	sessA.SetRefreshSuppressed(true)
	defer sessA.SetRefreshSuppressed(false)

	setComputerUseOwner("tab-a")
	if got := cuFinishAction("a"); strings.Contains(got, "refresh") {
		t.Fatalf("the script session must not take a crop: %q", got)
	}
	setComputerUseOwner("tab-b")
	if got := cuFinishAction("b"); !strings.Contains(got, "refresh") {
		t.Fatalf("another tab must keep its crop: %q", got)
	}
}

func TestComputerScriptRejectsBadPrograms(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	cases := []struct {
		args map[string]interface{}
		want string
	}{
		{map[string]interface{}{}, "missing steps"},
		{map[string]interface{}{"steps": "teleport ref=e1"}, "unknown action"},
		{map[string]interface{}{"steps": "click ref=e1 ref=e2"}, "duplicate argument"},
		{map[string]interface{}{"steps": "click ref"}, "does not take a bare argument"},
		{map[string]interface{}{"steps": "   "}, "missing steps"},
	}
	for _, tc := range cases {
		out := cuHandleScript(tc.args)
		if !strings.Contains(out, tc.want) {
			t.Fatalf("out = %q, want %q", out, tc.want)
		}
	}
}

func TestComputerScriptMapsEveryVerbToAHandler(t *testing.T) {
	cases := map[string]string{
		"click":            "ref=e1",
		"drag":             "from_ref=e1 to_ref=e2",
		"find":             "query=save",
		"focus":            `window="记事本"`,
		"key":              "keys=enter",
		"scroll":           "ref=e1 delta_y=2",
		"scroll_into_view": "ref=e1",
		"select":           "ref=e1",
		"type":             `text="hi"`,
		"wait":             "ms=10",
	}
	for _, verb := range computeruse.ScriptVerbs {
		src, ok := cases[verb]
		if !ok {
			t.Fatalf("no case for %q", verb)
		}
		steps, err := computeruse.ParseScript(verb + " " + src)
		if err != nil {
			t.Fatalf("%q: %v", verb, err)
		}
		handler, _, err := cuScriptStepTarget(steps[0])
		if err != nil {
			t.Fatalf("%q: %v", verb, err)
		}
		if handler == nil {
			t.Fatalf("%q has no handler", verb)
		}
	}
}

func TestComputerScriptPassesNumbersAsNumbers(t *testing.T) {
	steps, err := computeruse.ParseScript("click x=10 y=20 count=2")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	_, args, err := cuScriptStepTarget(steps[0])
	if err != nil {
		t.Fatalf("target: %v", err)
	}
	for _, key := range []string{"x", "y", "count"} {
		if _, ok := args[key].(int); !ok {
			t.Fatalf("%s = %#v, want an int", key, args[key])
		}
	}
}

func TestComputerScriptRefusesABareArgumentOnAnActionThatTakesNone(t *testing.T) {
	steps, err := computeruse.ParseScript("click ref")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, _, err := cuScriptStepTarget(steps[0]); err == nil {
		t.Fatal("a bare argument on click must be refused")
	}
}

func TestComputerScriptRejectsUnknownArguments(t *testing.T) {
	steps, err := computeruse.ParseScript("click ref=e3 bogus=1")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, _, err := cuScriptStepTarget(steps[0]); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("an unknown argument must be refused, got %v", err)
	}
}

func TestComputerScriptFocusPrefersTheWindowID(t *testing.T) {
	steps, err := computeruse.ParseScript(`focus id=42 window="Notepad"`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	_, args, err := cuScriptStepTarget(steps[0])
	if err != nil {
		t.Fatalf("target: %v", err)
	}
	if args["id"] != "42" {
		t.Fatalf("id = %#v, want 42", args["id"])
	}
	if _, ok := args["window"]; ok {
		t.Fatalf("the title substring must not compete with an exact id: %#v", args)
	}
}

func TestComputerScriptRejectsANonNumericCount(t *testing.T) {
	steps, err := computeruse.ParseScript("click count=twice")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, _, err := cuScriptStepTarget(steps[0]); err == nil {
		t.Fatal("a non-numeric count must be refused")
	}
}
