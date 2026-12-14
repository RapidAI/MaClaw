package computeruse

import (
	"strings"
	"testing"
)

func TestParseScriptReadsActionsAndArguments(t *testing.T) {
	steps, err := ParseScript(`
# a comment
click ref=e3
type ref=e3 text="hello world"
key enter
// another comment
wait ms=250 stable=true
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(steps) != 4 {
		t.Fatalf("got %d steps, want 4", len(steps))
	}
	if steps[0].Verb != "click" || steps[0].Line != 3 {
		t.Fatalf("first step = %+v", steps[0])
	}
	if v, ok := steps[1].Arg("text"); !ok || v != "hello world" {
		t.Fatalf("quoted value = %q ok=%v", v, ok)
	}
	if steps[1].Line != 4 {
		t.Fatalf("line = %d, want 4", steps[1].Line)
	}
	n, err := steps[3].IntArg("ms", 0)
	if err != nil || n != 250 {
		t.Fatalf("ms = %d err=%v", n, err)
	}
	b, err := steps[3].BoolArg("stable", false)
	if err != nil || !b {
		t.Fatalf("stable = %v err=%v", b, err)
	}
}

func TestParseScriptKeepsAnEmptyQuotedValue(t *testing.T) {
	steps, err := ParseScript(`type text=""`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if v, ok := steps[0].Arg("text"); !ok || v != "" {
		t.Fatalf("text = %q ok=%v", v, ok)
	}
}

func TestParseScriptRejectsUnknownAction(t *testing.T) {
	_, err := ParseScript("teleport ref=e1")
	if err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("err = %v, want unknown action", err)
	}
	if !strings.Contains(err.Error(), "click") {
		t.Fatalf("err = %v, want the allowed verbs", err)
	}
}

func TestParseScriptRejectsBadArguments(t *testing.T) {
	cases := []string{
		"click =e1",
		"click ref=e1 ref=e2",
		`type text="unterminated`,
	}
	for _, src := range cases {
		if _, err := ParseScript(src); err == nil {
			t.Fatalf("%q must not parse", src)
		}
	}
}

func TestParseScriptKeepsWindowsPathsIntact(t *testing.T) {
	steps, err := ParseScript(`type ref=e3 text="C:\temp\new.txt"`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	v, ok := steps[0].Arg("text")
	if !ok {
		t.Fatalf("text is missing: %#v", steps[0].Args)
	}
	if v != `C:\temp\new.txt` {
		t.Fatalf("the path was mangled: %q", v)
	}
}

func TestParseScriptKeepsAKeyComboThatHoldsAnEquals(t *testing.T) {
	steps, err := ParseScript("key ctrl+shift+=")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(steps[0].Positional) != 1 || steps[0].Positional[0] != "ctrl+shift+=" {
		t.Fatalf("positional = %#v args = %#v", steps[0].Positional, steps[0].Args)
	}
}

func TestParseScriptKeepsABareArgument(t *testing.T) {
	steps, err := ParseScript("key enter")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(steps[0].Positional) != 1 || steps[0].Positional[0] != "enter" {
		t.Fatalf("positional = %#v", steps[0].Positional)
	}
}

func TestScriptVerbSetIsClosed(t *testing.T) {
	for _, verb := range ScriptVerbs {
		if _, err := ParseScript(verb + " x=1"); err != nil {
			t.Fatalf("%q must be allowed: %v", verb, err)
		}
	}
	if _, err := ParseScript("teleport x=1"); err == nil {
		t.Fatal("a verb outside the set must be refused")
	}
}

func TestScriptStepDescribeKeepsTheExpectedOrder(t *testing.T) {
	step := ScriptStep{Verb: "click", Args: map[string]string{"count": "2", "ref": "e3"}}
	got := step.Describe()
	if !strings.Contains(got, "ref=") || !strings.Contains(got, "count=") {
		t.Fatalf("describe = %q", got)
	}
	if strings.Index(got, "ref=") > strings.Index(got, "count=") {
		t.Fatalf("describe must keep ref first: %q", got)
	}
}
