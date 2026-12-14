package computeruse

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ScriptVerbs are the actions a computer_script program may name. The set
// is closed on purpose: a typo has to fail at parse time instead of
// half-running a program against the desktop.
var ScriptVerbs = []string{
	"click",
	"drag",
	"find",
	"focus",
	"key",
	"scroll",
	"scroll_into_view",
	"select",
	"type",
	"wait",
}

// ScriptStep is one action in a script program.
type ScriptStep struct {
	// Verb is the action name, lower-cased.
	Verb string
	// Args holds the raw key=value arguments as written.
	Args map[string]string
	// Positional holds the bare arguments, such as the key combo in
	// "key enter". Only some actions take one.
	Positional []string
	// Line is the 1-based source line, for error messages.
	Line int
}

// ParseScript parses a script program into steps.
//
// One action per line: "verb key=value". A value may be quoted to carry
// spaces ("text=\"hello world\""). A bare argument is the positional
// form ("key enter"). Blank lines and lines starting with # or // are
// ignored.
func ParseScript(src string) ([]ScriptStep, error) {
	var steps []ScriptStep
	for i, raw := range strings.Split(src, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		tokens, err := splitScriptTokens(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if len(tokens) == 0 {
			continue
		}
		verb := strings.ToLower(strings.TrimSpace(tokens[0]))
		if !scriptVerbAllowed(verb) {
			return nil, fmt.Errorf("line %d: unknown action %q (allowed: %s)", lineNo, verb, strings.Join(ScriptVerbs, ", "))
		}
		args := make(map[string]string, len(tokens)-1)
		var positional []string
		for _, tok := range tokens[1:] {
			key, value, ok := strings.Cut(tok, "=")
			if ok && strings.TrimSpace(key) == "" {
				return nil, fmt.Errorf("line %d: argument %q has an empty key", lineNo, tok)
			}
			if !ok || !validScriptArgName(key) {
				// "ctrl+shift+=" is a key combo that happens to hold an
				// "=", not an argument named "ctrl+shift+".
				positional = append(positional, tok)
				continue
			}
			key = strings.TrimSpace(key)
			if _, dup := args[key]; dup {
				return nil, fmt.Errorf("line %d: duplicate argument %q", lineNo, key)
			}
			args[key] = value
		}
		steps = append(steps, ScriptStep{Verb: verb, Args: args, Positional: positional, Line: lineNo})
	}
	return steps, nil
}

// Arg returns one argument and whether it was present.
func (s ScriptStep) Arg(key string) (string, bool) {
	v, ok := s.Args[key]
	return v, ok
}

// IntArg returns an integer argument, or def when it was not written.
func (s ScriptStep) IntArg(key string, def int) (int, error) {
	v, ok := s.Args[key]
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("%s must be a number, got %q", key, v)
	}
	return n, nil
}

// BoolArg returns a boolean argument, or def when it was not written.
func (s ScriptStep) BoolArg(key string, def bool) (bool, error) {
	v, ok := s.Args[key]
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false, got %q", key, v)
}

// Describe renders the step for a transcript line.
func (s ScriptStep) Describe() string {
	parts := make([]string, 0, len(s.Args)+len(s.Positional))
	for _, pos := range s.Positional {
		parts = append(parts, strconv.Quote(pos))
	}
	for _, key := range scriptArgOrder(s.Verb) {
		if v, ok := s.Args[key]; ok {
			parts = append(parts, fmt.Sprintf("%s=%q", key, v))
		}
	}
	for key, v := range s.Args {
		if scriptArgOrdered(s.Verb, key) {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%q", key, v))
	}
	return s.Verb + " " + strings.Join(parts, " ")
}

func scriptVerbAllowed(verb string) bool {
	for _, v := range ScriptVerbs {
		if v == verb {
			return true
		}
	}
	return false
}

// scriptArgOrder keeps a transcript stable: the arguments a reader expects
// first come first, the rest follow in the order they were written.
func scriptArgOrder(verb string) []string {
	switch verb {
	case "click":
		return []string{"ref", "x", "y", "target", "button", "count"}
	case "type":
		return []string{"ref", "text"}
	case "key":
		return []string{"keys"}
	case "scroll":
		return []string{"ref", "x", "y", "delta_x", "delta_y"}
	case "select", "scroll_into_view":
		return []string{"ref"}
	case "drag":
		return []string{"from_ref", "to_ref", "from_x", "from_y", "to_x", "to_y"}
	case "wait":
		return []string{"ms", "stable", "timeout_ms"}
	case "focus":
		return []string{"id", "window"}
	case "find":
		return []string{"query", "window", "limit"}
	}
	return nil
}

// ScriptArgNames returns the argument names one verb accepts. The set is
// closed too: a misspelled argument (scroll delta=3) must fail at mapping
// time instead of quietly running that action with a default.
func ScriptArgNames(verb string) []string {
	return scriptArgOrder(verb)
}

// UnknownArgError returns an error naming the first argument the verb does
// not accept, in sorted order for a stable message.
func UnknownArgError(verb string, args map[string]string) error {
	allowed := map[string]bool{}
	for _, key := range ScriptArgNames(verb) {
		allowed[key] = true
	}
	var unknown []string
	for key := range args {
		if !allowed[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return fmt.Errorf("the %s action does not take %s=...", verb, unknown[0])
}

func scriptArgOrdered(verb, key string) bool {
	for _, k := range scriptArgOrder(verb) {
		if k == key {
			return true
		}
	}
	return false
}

// splitScriptTokens splits a line into tokens. A double-quoted value keeps
// its spaces; \" and \\ escape a quote and a backslash.
func splitScriptTokens(line string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	inQuote := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case inQuote:
			if ch == '\\' && i+1 < len(line) {
				i++
				// Only a quote and a backslash are escapes. A Windows
				// path is full of backslashes and must survive intact.
				switch line[i] {
				case '"':
					cur.WriteByte('"')
				case '\\':
					cur.WriteByte('\\')
				default:
					cur.WriteByte('\\')
					cur.WriteByte(line[i])
				}
				continue
			}
			if ch == '"' {
				inQuote = false
				continue
			}
			cur.WriteByte(ch)
		case ch == '"':
			inQuote = true
			inToken = true
		case ch == ' ' || ch == '\t':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated quoted value")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// validScriptArgName reports whether a token starts a key=value
// argument. A plain word is a name; "ctrl+shift+" is a key combo that
// happens to contain an "=" and has to stay positional.
func validScriptArgName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch == '_':
		case ch >= '0' && ch <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
