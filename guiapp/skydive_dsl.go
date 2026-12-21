package guiapp

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
)

// A11: a line-oriented action DSL. One action per line, a verb whitelist,
// integer coordinates, and quoted type text. A parse failure reports the
// offending line so the diagnostic can point at it. The JSON object form
// stays available: MACLAW_SKYDIVE_DSL=off restores JSON-only parsing, and
// the voice/wake prompts switch their format instruction with the switch.
// The voice, wake and partial prompts switch their format instruction
// with the switch; partial stays a single line either way.
func skydiveDSLEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DSL")), "off")
}

type skydiveActionPayload struct {
	Tool   string                 `json:"tool"`
	Ref    string                 `json:"ref"`
	X      int                    `json:"x"`
	Y      int                    `json:"y"`
	Text   string                 `json:"text"`
	Key    string                 `json:"key"`
	Say    string                 `json:"say"`
	Reason string                 `json:"reason"`
	Done   bool                   `json:"done"`
	Args   map[string]interface{} `json:"args"`
}

func skydiveActionFromPayload(payload skydiveActionPayload) skydiveToolCall {
	args := payload.Args
	if args == nil {
		args = map[string]interface{}{}
	}
	if payload.Ref != "" {
		args["ref"] = payload.Ref
	}
	if _, ok := args["x"]; !ok && (payload.X != 0 || payload.Y != 0) {
		args["x"] = payload.X
		args["y"] = payload.Y
	}
	if payload.Text != "" {
		args["text"] = payload.Text
	}
	if payload.Key != "" {
		args["key"] = payload.Key
	}
	tool := strings.TrimSpace(payload.Tool)
	if tool == "" {
		tool = "none"
	}
	return skydiveToolCall{Tool: tool, Args: args, Done: payload.Done, Say: skydiveParseSay(payload.Say), Reason: skydiveParseReason(payload.Reason)}
}

// skydiveParseActions parses a model reply into one or more actions.
// A leading '{' keeps the single-object JSON path, a leading '[' parses a
// JSON array (A10 batch), and anything else goes through the row DSL when
// enabled. A DSL failure records a diagnostic naming the bad line and
// yields no actions.
func skydiveParseActions(raw string) []skydiveToolCall {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	switch {
	case strings.HasPrefix(text, "["):
		var payloads []skydiveActionPayload
		if err := json.Unmarshal([]byte(text), &payloads); err != nil {
			return nil
		}
		out := make([]skydiveToolCall, 0, len(payloads))
		for _, p := range payloads {
			out = append(out, skydiveActionFromPayload(p))
		}
		return out
	case strings.HasPrefix(text, "{"):
		if call := skydiveParseAction(raw); call.Tool != "" {
			return []skydiveToolCall{call}
		}
		return nil
	case skydiveDSLEnabled():
		calls, badLine := skydiveParseRowDSL(text)
		if badLine > 0 {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "parse", Reason: "dsl_parse_error", Tool: "line " + strconv.Itoa(badLine)})
			return nil
		}
		return calls
	}
	// JSON-only mode keeps the old tolerance for prose wrapped around a
	// JSON object; a genuine "none" or an unparseable reply yields no
	// actions either way.
	if !skydiveDSLEnabled() {
		if call := skydiveParseAction(raw); call.Tool != "" && call.Tool != "none" {
			return []skydiveToolCall{call}
		}
	}
	return nil
}

// skydiveFirstAction parses one model reply and returns its first action,
// or {Tool:"none"} when the reply carries no action. Every single-action
// seam goes through it, so MACLAW_SKYDIVE_DSL switches the format for all
// of them, not only the batch seam.
func skydiveFirstAction(content string) skydiveToolCall {
	if calls := skydiveParseActions(content); len(calls) > 0 {
		return calls[0]
	}
	return skydiveToolCall{Tool: "none"}
}

func skydiveDSLInt(token string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(token))
	return n, err == nil
}

// skydiveParseRowDSL parses one action per line. It returns the parsed
// actions and the 1-based line number of the first bad line (0 on success).
// A pending say line attaches to the next action, or to the last one when
// it trails the batch.
func skydiveParseRowDSL(raw string) ([]skydiveToolCall, int) {
	var out []skydiveToolCall
	pendingSay := ""
	flushSay := func(call *skydiveToolCall) {
		if pendingSay != "" && call != nil {
			call.Say = skydiveParseSay(pendingSay)
			pendingSay = ""
		}
	}
	for idx, line := range strings.Split(raw, "\n") {
		lineNo := idx + 1
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		verb := strings.ToLower(fields[0])
		rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		switch verb {
		case "none":
			call := skydiveToolCall{Tool: "none", Args: map[string]interface{}{}}
			flushSay(&call)
			out = append(out, call)
		case "done":
			call := skydiveToolCall{Tool: "none", Args: map[string]interface{}{}, Done: true}
			flushSay(&call)
			out = append(out, call)
		case "escalate":
			call := skydiveToolCall{Tool: "escalate", Args: map[string]interface{}{}, Reason: skydiveParseReason(rest)}
			flushSay(&call)
			out = append(out, call)
		case "say":
			if rest == "" {
				return nil, lineNo
			}
			pendingSay = rest
		case "click":
			call, ok := skydiveDSLClick(rest)
			if !ok {
				return nil, lineNo
			}
			flushSay(&call)
			out = append(out, call)
		case "scroll":
			call, ok := skydiveDSLScroll(rest)
			if !ok {
				return nil, lineNo
			}
			flushSay(&call)
			out = append(out, call)
		case "key":
			if rest == "" {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": rest, "keys": rest}}
			flushSay(&call)
			out = append(out, call)
		case "type":
			text, ok := skydiveDSLQuoted(rest)
			if !ok {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": text}}
			flushSay(&call)
			out = append(out, call)
		case "focus":
			if rest == "" {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"title": rest}}
			flushSay(&call)
			out = append(out, call)
		case "drag":
			parts := strings.Fields(rest)
			if len(parts) != 4 {
				return nil, lineNo
			}
			nums := make([]int, 4)
			for i, p := range parts {
				n, ok := skydiveDSLInt(p)
				if !ok {
					return nil, lineNo
				}
				nums[i] = n
			}
			call := skydiveToolCall{Tool: "computer_drag", Args: map[string]interface{}{"x1": nums[0], "y1": nums[1], "x2": nums[2], "y2": nums[3]}}
			flushSay(&call)
			out = append(out, call)
		default:
			return nil, lineNo
		}
	}
	if pendingSay != "" && len(out) > 0 {
		out[len(out)-1].Say = skydiveParseSay(pendingSay)
	}
	return out, 0
}

func skydiveDSLClick(rest string) (skydiveToolCall, bool) {
	if strings.HasPrefix(rest, "ref:") {
		name := strings.TrimSpace(strings.TrimPrefix(rest, "ref:"))
		if name == "" {
			return skydiveToolCall{}, false
		}
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": name}}, true
	}
	parts := strings.Fields(rest)
	if len(parts) != 2 {
		return skydiveToolCall{}, false
	}
	x, okX := skydiveDSLInt(parts[0])
	y, okY := skydiveDSLInt(parts[1])
	if !okX || !okY {
		return skydiveToolCall{}, false
	}
	return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": x, "y": y}}, true
}

func skydiveDSLScroll(rest string) (skydiveToolCall, bool) {
	switch strings.ToLower(rest) {
	case "up":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": -3}}, true
	case "down":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}, true
	}
	parts := strings.Fields(rest)
	if len(parts) == 1 {
		if dy, ok := skydiveDSLInt(parts[0]); ok {
			return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": dy}}, true
		}
		return skydiveToolCall{}, false
	}
	if len(parts) == 2 {
		dx, okX := skydiveDSLInt(parts[0])
		dy, okY := skydiveDSLInt(parts[1])
		if okX && okY {
			return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": dx, "delta_y": dy}}, true
		}
	}
	return skydiveToolCall{}, false
}

// skydiveDSLQuoted decodes a double-quoted string supporting backslash
// escapes for n, backslash and double quote. Anything else is an error.
func skydiveDSLQuoted(rest string) (string, bool) {
	if len(rest) < 2 || rest[0] != 34 || rest[len(rest)-1] != 34 {
		return "", false
	}
	body := rest[1 : len(rest)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != 92 {
			b.WriteByte(body[i])
			continue
		}
		i++
		if i >= len(body) {
			return "", false
		}
		switch body[i] {
		case 'n':
			b.WriteByte(10)
		case 92:
			b.WriteByte(92)
		case 34:
			b.WriteByte(34)
		default:
			return "", false
		}
	}
	return b.String(), true
}
