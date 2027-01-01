package guiapp

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
	X       int                    `json:"x"`
	Y       int                    `json:"y"`
	Width   int                    `json:"width"`
	Height  int                    `json:"height"`
	CenterX int                    `json:"center_x"`
	CenterY int                    `json:"center_y"`
	Size    string                 `json:"size"`
	Text    string                 `json:"text"`
	Key    string                 `json:"key"`
	Keys   string                 `json:"keys"`
	Window string                 `json:"window"`
	Title  string                 `json:"title"`
	DeltaX int                    `json:"delta_x"`
	DeltaY int                    `json:"delta_y"`
	Say    string                 `json:"say"`
	Reason string                 `json:"reason"`
	Plan   string                 `json:"plan"`
	Done   bool                   `json:"done"`
	Args   map[string]interface{} `json:"args"`
}

func skydiveArgRepairEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_ARG_REPAIR")), "off")
}

// skydiveParseFiniteInt extracts a finite integer from a JSON number or
// (when repair is enabled) a numeric string such as "320" or "320.0".
// NaN, Inf, and non-numeric strings are rejected.
func skydiveParseFiniteInt(v interface{}, allowString bool) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(math.Round(n)), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return int(math.Round(f)), true
	case string:
		if !allowString {
			return 0, false
		}
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return int(math.Round(f)), true
	}
	return 0, false
}

var skydiveNumericArgKeys = []string{
	"x", "y", "width", "height", "center_x", "center_y", "delta_x", "delta_y",
	"from_x", "from_y", "to_x", "to_y", "x1", "y1", "x2", "y2",
}

// skydiveDecodeActionPayloadMap decodes a JSON object map into a
// skydiveActionPayload, conservatively repairing stringified args objects
// and string-encoded numeric coordinates when MACLAW_SKYDIVE_ARG_REPAIR
// is enabled (N4).
func skydiveDecodeActionPayloadMap(m map[string]interface{}) (skydiveActionPayload, bool) {
	if len(m) == 0 {
		return skydiveActionPayload{}, false
	}
	repair := skydiveArgRepairEnabled()
	var p skydiveActionPayload
	p.Tool = skydiveArgString(m, "tool")
	p.Ref = skydiveArgString(m, "ref")
	p.Text = skydiveArgString(m, "text")
	p.Key = skydiveArgString(m, "key")
	p.Keys = skydiveArgString(m, "keys")
	p.Window = skydiveArgString(m, "window")
	p.Title = skydiveArgString(m, "title")
	p.Say = skydiveArgString(m, "say")
	p.Reason = skydiveArgString(m, "reason")
	p.Plan = skydiveArgString(m, "plan")
	p.Size = skydiveArgString(m, "size")
	if b, ok := skydiveCheckBool(m["done"]); ok {
		p.Done = b
	}
	if v, ok := m["x"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.X = n
	}
	if v, ok := m["y"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.Y = n
	}
	if v, ok := m["width"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.Width = n
	}
	if v, ok := m["height"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.Height = n
	}
	if v, ok := m["center_x"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.CenterX = n
	}
	if v, ok := m["center_y"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.CenterY = n
	}
	if v, ok := m["delta_x"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.DeltaX = n
	}
	if v, ok := m["delta_y"]; ok && v != nil {
		n, ok := skydiveParseFiniteInt(v, repair)
		if !ok {
			return skydiveActionPayload{}, false
		}
		p.DeltaY = n
	}
	if rawArgs, ok := m["args"]; ok && rawArgs != nil {
		switch a := rawArgs.(type) {
		case map[string]interface{}:
			p.Args = a
		case string:
			if repair {
				trimmed := strings.TrimSpace(a)
				if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
					var nested map[string]interface{}
					if err := json.Unmarshal([]byte(trimmed), &nested); err == nil && nested != nil {
						p.Args = nested
					}
				}
			}
		}
	}
	if p.Args != nil && repair {
		for _, k := range skydiveNumericArgKeys {
			if v, exists := p.Args[k]; exists && v != nil {
				n, ok := skydiveParseFiniteInt(v, true)
				if !ok {
					return skydiveActionPayload{}, false
				}
				p.Args[k] = n
			}
		}
	}
	if strings.TrimSpace(p.Ref) == "" {
		if _, hasX := m["x"]; hasX && m["x"] != nil {
			if p.Args == nil {
				p.Args = map[string]interface{}{}
			}
			if _, exists := p.Args["x"]; !exists {
				p.Args["x"] = p.X
			}
		}
		if _, hasY := m["y"]; hasY && m["y"] != nil {
			if p.Args == nil {
				p.Args = map[string]interface{}{}
			}
			if _, exists := p.Args["y"]; !exists {
				p.Args["y"] = p.Y
			}
		}
	}
	if _, hasCX := m["center_x"]; hasCX && m["center_x"] != nil {
		if p.Args == nil {
			p.Args = map[string]interface{}{}
		}
		if _, exists := p.Args["center_x"]; !exists {
			p.Args["center_x"] = p.CenterX
		}
	}
	if _, hasCY := m["center_y"]; hasCY && m["center_y"] != nil {
		if p.Args == nil {
			p.Args = map[string]interface{}{}
		}
		if _, exists := p.Args["center_y"]; !exists {
			p.Args["center_y"] = p.CenterY
		}
	}
	if p.Size != "" {
		if p.Args == nil {
			p.Args = map[string]interface{}{}
		}
		if _, exists := p.Args["size"]; !exists {
			p.Args["size"] = p.Size
		}
	}
	// S2: reject mutually exclusive rect and center zoom forms in JSON.
	if strings.EqualFold(strings.TrimSpace(p.Tool), "zoom") && p.Args != nil {
		_, hasCX := p.Args["center_x"]
		_, hasCY := p.Args["center_y"]
		_, hasW := p.Args["width"]
		_, hasH := p.Args["height"]
		if (hasCX || hasCY) && (hasW || hasH || p.Width != 0 || p.Height != 0) {
			return skydiveActionPayload{}, false
		}
	}
	if strings.TrimSpace(p.Tool) == "" && !p.Done {
		return skydiveActionPayload{}, false
	}
	return p, true
}

func skydiveDecodeActionJSON(raw string) (skydiveActionPayload, bool) {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return skydiveActionPayload{}, false
	}
	return skydiveDecodeActionPayloadMap(m)
}

func skydiveDecodeActionArrayJSON(raw string) ([]skydiveActionPayload, bool) {
	var items []map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &items); err != nil || len(items) == 0 {
		return nil, false
	}
	out := make([]skydiveActionPayload, 0, len(items))
	for _, m := range items {
		if p, ok := skydiveDecodeActionPayloadMap(m); ok {
			out = append(out, p)
		}
	}
	return out, len(out) > 0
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
	if _, ok := args["width"]; !ok && payload.Width != 0 {
		args["width"] = payload.Width
	}
	if _, ok := args["height"]; !ok && payload.Height != 0 {
		args["height"] = payload.Height
	}
	if payload.Text != "" {
		args["text"] = payload.Text
	}
	keyVal := strings.TrimSpace(payload.Key)
	if keyVal == "" {
		keyVal = strings.TrimSpace(payload.Keys)
	}
	if keyVal != "" {
		if _, ok := args["key"]; !ok {
			args["key"] = keyVal
		}
		if _, ok := args["keys"]; !ok {
			args["keys"] = keyVal
		}
	} else {
		if s, _ := args["key"].(string); strings.TrimSpace(s) != "" {
			if _, ok := args["keys"]; !ok {
				args["keys"] = strings.TrimSpace(s)
			}
		} else if s, _ := args["keys"].(string); strings.TrimSpace(s) != "" {
			if _, ok := args["key"]; !ok {
				args["key"] = strings.TrimSpace(s)
			}
		}
	}
	winVal := strings.TrimSpace(payload.Window)
	if winVal == "" {
		winVal = strings.TrimSpace(payload.Title)
	}
	if winVal != "" {
		if _, ok := args["window"]; !ok {
			args["window"] = winVal
		}
		if _, ok := args["title"]; !ok {
			args["title"] = winVal
		}
	} else {
		if s, _ := args["window"].(string); strings.TrimSpace(s) != "" {
			if _, ok := args["title"]; !ok {
				args["title"] = strings.TrimSpace(s)
			}
		} else if s, _ := args["title"].(string); strings.TrimSpace(s) != "" {
			if _, ok := args["window"]; !ok {
				args["window"] = strings.TrimSpace(s)
			}
		}
	}
	if payload.DeltaX != 0 {
		if _, ok := args["delta_x"]; !ok {
			args["delta_x"] = payload.DeltaX
		}
	}
	if payload.DeltaY != 0 {
		if _, ok := args["delta_y"]; !ok {
			args["delta_y"] = payload.DeltaY
		}
	}
	tool := strings.TrimSpace(payload.Tool)
	if tool == "" {
		tool = "none"
	}
	return skydiveToolCall{Tool: tool, Args: args, Done: payload.Done, Say: skydiveParseSay(payload.Say), Reason: skydiveParseReason(payload.Reason), Plan: skydiveParseShortPlan(payload.Plan)}
}

// skydiveStripCodeFence removes a single outer markdown code fence
// (``` or ```json / ```text) that models frequently wrap around DSL or JSON.
func skydiveStripCodeFence(text string) string {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	nl := strings.IndexByte(s, '\n')
	if nl < 0 {
		return s
	}
	body := s[nl+1:]
	if closeIdx := strings.LastIndex(body, "```"); closeIdx >= 0 {
		body = body[:closeIdx]
	}
	return strings.TrimSpace(body)
}

// skydiveExtractFencedBlock returns the body of the first markdown code fence
// embedded after leading prose (skydiveStripCodeFence already handles a reply
// that starts with a fence). Returns "" when no complete fence exists.
func skydiveExtractFencedBlock(text string) string {
	start := strings.Index(text, "```")
	if start < 0 {
		return ""
	}
	afterOpen := text[start+3:]
	nl := strings.IndexByte(afterOpen, '\n')
	if nl < 0 {
		return ""
	}
	body := afterOpen[nl+1:]
	closeIdx := strings.Index(body, "```")
	if closeIdx < 0 {
		return ""
	}
	return strings.TrimSpace(body[:closeIdx])
}

func skydiveParseEmbeddedJSONActions(text string) []skydiveToolCall {
	// Try JSON array first when an object array appears in prose.
	if aStart := strings.Index(text, "["); aStart >= 0 {
		if aEnd := strings.LastIndex(text, "]"); aEnd > aStart {
			if payloads, ok := skydiveDecodeActionArrayJSON(text[aStart : aEnd+1]); ok {
				out := make([]skydiveToolCall, 0, len(payloads))
				for _, p := range payloads {
					out = append(out, skydiveActionFromPayload(p))
				}
				return out
			}
		}
	}
	if oStart := strings.Index(text, "{"); oStart >= 0 {
		if oEnd := strings.LastIndex(text, "}"); oEnd > oStart {
			if payload, ok := skydiveDecodeActionJSON(text[oStart : oEnd+1]); ok {
				return []skydiveToolCall{skydiveActionFromPayload(payload)}
			}
		}
	}
	return nil
}

// skydiveParseActions parses a model reply into one or more actions.
// It stays pure and keeps returning nil on parse failure so existing DSL
// tests and M2 watch-fill keep their contract.
func skydiveParseActions(raw string) []skydiveToolCall {
	calls, _ := skydiveParseActionsWithStatus(raw)
	return calls
}

// skydiveParseActionsWithStatus is the pure parser behind skydiveParseActions
// that also reports whether a non-empty reply failed to parse (distinct from
// an intentional `none` / `{"tool":"none"}` reply).
func skydiveParseActionsWithStatus(raw string) ([]skydiveToolCall, bool) {
	text := skydiveStripCodeFence(raw)
	if text == "" {
		return nil, false
	}
	switch {
	case strings.HasPrefix(text, "["):
		payloads, ok := skydiveDecodeActionArrayJSON(text)
		if !ok {
			return nil, true
		}
		out := make([]skydiveToolCall, 0, len(payloads))
		for _, p := range payloads {
			out = append(out, skydiveActionFromPayload(p))
		}
		return out, false
	case strings.HasPrefix(text, "{"):
		payload, ok := skydiveDecodeActionJSON(text)
		if !ok {
			return nil, true
		}
		return []skydiveToolCall{skydiveActionFromPayload(payload)}, false
	case skydiveDSLEnabled():
		calls, badLine := skydiveParseRowDSL(text)
		if badLine > 0 {
			if embedded := skydiveParseEmbeddedJSONActions(text); len(embedded) > 0 {
				log.Printf("[skydive] parse fallback=embedded_json calls=%d", len(embedded))
				return embedded, false
			}
			if fenced := skydiveExtractFencedBlock(text); fenced != "" {
				if fencedCalls, fencedBad := skydiveParseRowDSL(fenced); fencedBad == 0 && len(fencedCalls) > 0 {
					log.Printf("[skydive] parse fallback=embedded_fence calls=%d", len(fencedCalls))
					return fencedCalls, false
				}
			}
			// Models occasionally omit the "say " prefix on a brief single-line
			// explanation before emitting valid DSL lines (e.g. "先打开文件对话框。\nkey ctrl+o"),
			// or glue the explanation directly onto a DSL verb on line 1
			// (e.g. "切换到 Word 文档，准备输入简历。focus 文档1 - Word").
			// When line 1 fails but the remainder parses cleanly as DSL, treat
			// the leading prose as Say instead of dropping the whole action.
			if badLine == 1 {
				for _, cand := range skydiveLeadingProseDSLCandidates(text) {
					if restCalls, restBad := skydiveParseRowDSL(cand.rest); restBad == 0 && len(restCalls) > 0 {
						if restCalls[0].Say == "" && cand.lead != "" {
							restCalls[0].Say = skydiveParseSay(cand.lead)
						}
						log.Printf("[skydive] parse fallback=implicit_say calls=%d", len(restCalls))
						return restCalls, false
					}
				}
				// When the model replies with a brief plain Chinese sentence
				// (e.g. "请再说一遍，我没听清你要做什么。") without a "say " or
				// "none" prefix, surface it as a no-op Say so the operator sees
				// feedback on the work card instead of silent failure.
				if say := skydivePlainChineseSay(text); say != "" {
					log.Printf("[skydive] parse fallback=plain_say len=%d", len(say))
					return []skydiveToolCall{{Tool: "none", Args: map[string]interface{}{}, Say: say}}, false
				}
			}
			if lenient := skydiveParseRowDSLLenient(text); len(lenient) > 0 {
				log.Printf("[skydive] parse fallback=lenient_dsl calls=%d", len(lenient))
				return lenient, false
			}
			badLineText := ""
			if lines := strings.Split(text, "\n"); badLine-1 >= 0 && badLine-1 < len(lines) {
				badLineText = skydiveTruncateRunes(skydiveOneLine(redactCredentialText(lines[badLine-1])), 80)
			}
			preview := skydiveTruncateRunes(skydiveOneLine(redactCredentialText(text)), 160)
			log.Printf("[skydive] dsl_parse_error line=%d len=%d bad_line=%q preview=%q", badLine, len(text), badLineText, preview)
			skydiveDiagRecord(skydiveDiagEntry{Phase: "parse", Reason: "dsl_parse_error", Tool: "line " + strconv.Itoa(badLine)})
			return nil, true
		}
		return calls, false
	}
	// JSON-only mode keeps the old tolerance for prose wrapped around a
	// JSON object; a genuine "none" yields no parse error.
	if !skydiveDSLEnabled() {
		if embedded := skydiveParseEmbeddedJSONActions(text); len(embedded) > 0 {
			return embedded, false
		}
		return nil, true
	}
	return nil, false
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
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(token), ","))
	if n, err := strconv.Atoi(s); err == nil {
		return n, true
	}
	if !skydiveArgRepairEnabled() {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return int(math.Round(f)), true
}

// skydiveParseRowDSLLenient recovers valid DSL actions from multi-line scripts
// where the model interspersed plain Chinese narration lines (without "say ")
// between action groups (e.g. drawing strokes in Paint). It only succeeds when
// every non-DSL line is a plain Chinese narration sentence and at least one
// concrete DSL action is recovered; malformed English DSL still returns nil.
func skydiveParseRowDSLLenient(raw string) []skydiveToolCall {
	lines := skydiveSplitDSLLines(raw)
	if len(lines) < 2 {
		return nil
	}
	var out []skydiveToolCall
	pendingSay := ""
	pendingPlan := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if calls, bad := skydiveParseRowDSL(trimmed); bad == 0 && len(calls) > 0 {
			// A standalone "plan ..." line became Tool:"none"+Plan; keep it as
			// pendingPlan so it attaches to the next real action.
			if len(calls) == 1 && calls[0].Tool == "none" && calls[0].Plan != "" && !strings.HasPrefix(strings.ToLower(trimmed), "none") {
				pendingPlan = calls[0].Plan
				continue
			}
			// A standalone "say ..." line became Tool:"none"+Say; keep it as
			// pendingSay so it attaches to the next real action.
			if len(calls) == 1 && calls[0].Tool == "none" && calls[0].Say != "" && !strings.HasPrefix(strings.ToLower(trimmed), "none") {
				pendingSay = calls[0].Say
				continue
			}
			if pendingSay != "" && calls[0].Say == "" {
				calls[0].Say = skydiveParseSay(pendingSay)
				pendingSay = ""
			}
			if pendingPlan != "" && calls[0].Plan == "" {
				calls[0].Plan = skydiveParseShortPlan(pendingPlan)
				pendingPlan = ""
			}
			out = append(out, calls...)
			continue
		}
		if say := skydivePlainChineseSay(trimmed); say != "" {
			pendingSay = say
			continue
		}
		// Any non-narration malformed line aborts lenient recovery so broken
		// DSL arguments are never silently skipped.
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	if pendingPlan != "" && out[len(out)-1].Plan == "" {
		out[len(out)-1].Plan = skydiveParseShortPlan(pendingPlan)
	}
	return out
}

// skydivePlainChineseSay detects a short, single-line Chinese conversational
// reply (no JSON/code/DSL structure) so it can be surfaced as a no-op Say
// instead of being silently dropped as dsl_parse_error.
func skydivePlainChineseSay(text string) string {
	s := strings.TrimSpace(text)
	if s == "" || strings.ContainsAny(s, "\r\n{}[]`") {
		return ""
	}
	if utf8.RuneCountInString(s) > 80 {
		return ""
	}
	first, _ := utf8.DecodeRuneInString(s)
	if !unicode.Is(unicode.Han, first) {
		return ""
	}
	hanCount := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			hanCount++
		}
	}
	if hanCount < 4 {
		return ""
	}
	return skydiveParseSay(s)
}

type skydiveProseDSLCandidate struct {
	lead string
	rest string
}

// skydiveLeadingProseDSLCandidates returns candidate (lead, rest) splits when
// line 1 failed DSL parsing: first a verb glued onto line 1 (e.g. "切换到 Word。focus Word"),
// then dropping line 1 as prose before a newline. Trying both in order ensures
// an incidental English word in line-1 prose never blocks the newline fallback.
func skydiveLeadingProseDSLCandidates(text string) []skydiveProseDSLCandidate {
	var out []skydiveProseDSLCandidate
	firstLine := text
	tail := ""
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		firstLine = text[:nl]
		tail = text[nl:]
	}
	verbs := []string{
		"computer_focus ", "computer_open ", "computer_launch ", "computer_click ",
		"computer_type ", "computer_key ", "computer_scroll ", "computer_drag ",
		"say ", "plan ", "focus ", "open ", "launch ", "click ", "type ", "key ", "scroll ", "drag ", "select ", "zoom ", "zoom_at ", "point ",
	}
	lower := strings.ToLower(firstLine)
	bestIdx := -1
	for _, v := range verbs {
		idx := strings.Index(lower, v)
		if idx <= 0 {
			continue
		}
		prev := firstLine[idx-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' {
			continue
		}
		if bestIdx < 0 || idx < bestIdx {
			bestIdx = idx
		}
	}
	if bestIdx > 0 {
		l := strings.TrimSpace(firstLine[:bestIdx])
		r := strings.TrimSpace(firstLine[bestIdx:] + tail)
		if r != "" {
			out = append(out, skydiveProseDSLCandidate{lead: l, rest: r})
		}
	}
	if nl := strings.IndexByte(text, '\n'); nl > 0 {
		l := strings.TrimSpace(text[:nl])
		r := strings.TrimSpace(text[nl+1:])
		if r != "" {
			out = append(out, skydiveProseDSLCandidate{lead: l, rest: r})
		}
	}
	return out
}

// skydiveSplitDSLLines splits raw DSL text into logical lines while keeping
// literal newlines inside double-quoted strings (e.g. multiline `type "..."`
// payloads such as resumes or emails) attached to the same logical statement.
func skydiveSplitDSLLines(raw string) []string {
	var lines []string
	var cur strings.Builder
	inQuote := false
	curlyQuote := false
	escaped := false
	for i := 0; i < len(raw); {
		b := raw[i]
		if escaped {
			cur.WriteByte(b)
			escaped = false
			i++
			continue
		}
		if inQuote && b == '\\' {
			cur.WriteByte(b)
			escaped = true
			i++
			continue
		}
		if !inQuote && strings.HasPrefix(raw[i:], "\u201c") {
			inQuote = true
			curlyQuote = true
			cur.WriteString("\u201c")
			i += len("\u201c")
			continue
		}
		if inQuote && curlyQuote && strings.HasPrefix(raw[i:], "\u201d") {
			inQuote = false
			curlyQuote = false
			cur.WriteString("\u201d")
			i += len("\u201d")
			continue
		}
		if !curlyQuote && b == '"' {
			inQuote = !inQuote
			cur.WriteByte(b)
			i++
			continue
		}
		if b == '\n' && !inQuote {
			lines = append(lines, cur.String())
			cur.Reset()
			i++
			continue
		}
		if b == '\r' {
			// Normalize CRLF to LF both outside and inside multiline quoted strings.
			i++
			continue
		}
		cur.WriteByte(b)
		i++
	}
	lines = append(lines, cur.String())
	return lines
}

// skydiveParseRowDSL parses one action per line. It returns the parsed
// actions and the 1-based line number of the first bad line (0 on success).
// A pending say line attaches to the next action, or to the last one when
// it trails the batch.
func skydiveParseRowDSL(raw string) ([]skydiveToolCall, int) {
	var out []skydiveToolCall
	pendingSay := ""
	pendingPlan := ""
	flushSay := func(call *skydiveToolCall) {
		if pendingSay != "" && call != nil {
			call.Say = skydiveParseSay(pendingSay)
			pendingSay = ""
		}
		if pendingPlan != "" && call != nil {
			call.Plan = skydiveParseShortPlan(pendingPlan)
			pendingPlan = ""
		}
	}
	for idx, line := range skydiveSplitDSLLines(raw) {
		lineNo := idx + 1
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		rawVerb := fields[0]
		verb := strings.ToLower(rawVerb)
		rest := strings.TrimSpace(strings.TrimPrefix(line, rawVerb))
		if strings.HasPrefix(verb, "say:") || strings.HasPrefix(verb, "say：") {
			suffix := strings.TrimPrefix(strings.TrimPrefix(rawVerb[3:], ":"), "：")
			if suffix != "" && rest != "" {
				rest = suffix + " " + rest
			} else if suffix != "" {
				rest = suffix
			}
			verb = "say"
		}
		if strings.HasPrefix(verb, "plan:") || strings.HasPrefix(verb, "plan：") {
			suffix := strings.TrimPrefix(strings.TrimPrefix(rawVerb[4:], ":"), "：")
			if suffix != "" && rest != "" {
				rest = suffix + " " + rest
			} else if suffix != "" {
				rest = suffix
			}
			verb = "plan"
		}
		if len(verb) > 4 && strings.HasPrefix(verb, "none") {
			afterNone := strings.TrimLeft(rawVerb[4:], "，,。.:：;；—- ")
			if afterNone != rawVerb[4:] {
				verb = "none"
				if afterNone != "" && rest != "" {
					rest = afterNone + " " + rest
				} else if afterNone != "" {
					rest = afterNone
				}
			}
		}
		verb = strings.TrimPrefix(verb, "computer_")
		switch verb {
		case "none":
			call := skydiveToolCall{Tool: "none", Args: map[string]interface{}{}}
			if pendingSay == "" && rest != "" {
				sayText := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(rest, "说："), "说:"))
				if sayText != "" {
					call.Say = skydiveParseSay(sayText)
				}
			}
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
		case "zoom":
			parts := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(rest))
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
			call := skydiveToolCall{Tool: "zoom", Args: map[string]interface{}{
				"x": nums[0], "y": nums[1], "width": nums[2], "height": nums[3],
			}}
			flushSay(&call)
			out = append(out, call)
		case "zoom_at":
			parts := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(rest))
			if len(parts) < 2 || len(parts) > 3 {
				return nil, lineNo
			}
			cx, okX := skydiveDSLInt(parts[0])
			cy, okY := skydiveDSLInt(parts[1])
			if !okX || !okY {
				return nil, lineNo
			}
			size := "medium"
			if len(parts) == 3 {
				s := strings.ToLower(strings.TrimSpace(parts[2]))
				if s != "small" && s != "medium" && s != "large" {
					return nil, lineNo
				}
				size = s
			}
			call := skydiveToolCall{Tool: "zoom", Args: map[string]interface{}{
				"center_x": cx, "center_y": cy, "size": size,
			}}
			flushSay(&call)
			out = append(out, call)
		case "point":
			call, ok := skydiveDSLPoint(rest)
			if !ok {
				return nil, lineNo
			}
			flushSay(&call)
			out = append(out, call)
		case "say":
			if rest == "" {
				return nil, lineNo
			}
			pendingSay = rest
		case "plan":
			if rest == "" {
				return nil, lineNo
			}
			pendingPlan = rest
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
			k := skydiveDSLKeyArg(rest)
			if k == "" {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": k, "keys": k}}
			flushSay(&call)
			out = append(out, call)
		case "type":
			text, ok := skydiveDSLQuoted(skydiveDSLStripArgPrefix(rest, "text"))
			if !ok {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": text}}
			flushSay(&call)
			out = append(out, call)
		case "observe":
			// PlaybookBeforePerception tells models to call computer_observe
			// with an optional window substring. Skydive already observed the
			// foreground window, so a bare observe is a no-op while
			// observe/computer_observe window="..." maps to computer_focus.
			if win := skydiveDSLWindowArg(rest); win != "" {
				call := skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"window": win, "title": win}}
				flushSay(&call)
				out = append(out, call)
			} else {
				call := skydiveToolCall{Tool: "none", Args: map[string]interface{}{}}
				flushSay(&call)
				out = append(out, call)
			}
		case "open", "launch":
			app := skydiveDSLAppArg(rest)
			if app == "" {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_launch", Args: map[string]interface{}{"app": app, "name": app}}
			flushSay(&call)
			out = append(out, call)
		case "focus":
			win := skydiveDSLWindowArg(rest)
			if win == "" {
				return nil, lineNo
			}
			// cuHandleFocus reads "window", while skydiveCaption reads "title".
			call := skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"window": win, "title": win}}
			flushSay(&call)
			out = append(out, call)
		case "select":
			ref, ok := skydiveDSLRefToken(rest)
			if !ok {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_select", Args: map[string]interface{}{"ref": ref}}
			flushSay(&call)
			out = append(out, call)
		case "scroll_into_view":
			ref, ok := skydiveDSLRefToken(rest)
			if !ok {
				return nil, lineNo
			}
			call := skydiveToolCall{Tool: "computer_scroll_into_view", Args: map[string]interface{}{"ref": ref}}
			flushSay(&call)
			out = append(out, call)
		case "drag":
			parts := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(rest))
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
			// cuHandleDrag reads from_x/from_y/to_x/to_y; keep x1/y1/x2/y2 for
			// existing callers and tests.
			call := skydiveToolCall{Tool: "computer_drag", Args: map[string]interface{}{
				"from_x": nums[0], "from_y": nums[1], "to_x": nums[2], "to_y": nums[3],
				"x1": nums[0], "y1": nums[1], "x2": nums[2], "y2": nums[3],
			}}
			flushSay(&call)
			out = append(out, call)
		default:
			return nil, lineNo
		}
	}
	if pendingSay != "" {
		if len(out) > 0 {
			out[len(out)-1].Say = skydiveParseSay(pendingSay)
		} else {
			out = append(out, skydiveToolCall{Tool: "none", Args: map[string]interface{}{}, Say: skydiveParseSay(pendingSay)})
		}
	}
	if pendingPlan != "" {
		if len(out) > 0 {
			out[len(out)-1].Plan = skydiveParseShortPlan(pendingPlan)
		} else {
			out = append(out, skydiveToolCall{Tool: "none", Args: map[string]interface{}{}, Plan: skydiveParseShortPlan(pendingPlan)})
		}
	}
	return out, 0
}

func skydiveDSLStripArgPrefix(rest string, names ...string) string {
	s := strings.TrimSpace(rest)
	lower := strings.ToLower(s)
	for _, name := range names {
		for _, sep := range []string{"=", ":"} {
			prefix := name + sep
			if strings.HasPrefix(lower, prefix) {
				return strings.TrimSpace(s[len(prefix):])
			}
		}
	}
	return s
}

func skydiveDSLAppArg(rest string) string {
	s := skydiveDSLStripArgPrefix(rest, "app", "name", "window", "title")
	if s == "" {
		return ""
	}
	if unquoted, ok := skydiveDSLQuoted(s); ok {
		return strings.TrimSpace(unquoted)
	}
	return strings.TrimSpace(strings.Trim(s, "'\""))
}

func skydiveDSLWindowArg(rest string) string {
	s := skydiveDSLStripArgPrefix(rest, "window", "title")
	if s == "" {
		return ""
	}
	if unquoted, ok := skydiveDSLQuoted(s); ok {
		return strings.TrimSpace(unquoted)
	}
	return strings.TrimSpace(strings.Trim(s, "'\""))
}

func skydiveDSLKeyArg(rest string) string {
	s := skydiveDSLStripArgPrefix(rest, "keys", "key")
	if s == "" {
		return ""
	}
	if unquoted, ok := skydiveDSLQuoted(s); ok {
		return strings.TrimSpace(unquoted)
	}
	return strings.TrimSpace(strings.Trim(s, "'\""))
}

func skydiveDSLRefToken(rest string) (string, bool) {
	s := strings.TrimSpace(rest)
	if s == "" {
		return "", false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "ref:") || strings.HasPrefix(lower, "ref=") {
		after := strings.TrimSpace(s[4:])
		if fields := strings.Fields(after); len(fields) > 0 {
			after = fields[0]
		}
		name := strings.TrimSpace(strings.Trim(after, "'\"，,。.;；—-()（）"))
		return name, name != ""
	}
	first := s
	if fields := strings.Fields(s); len(fields) > 0 {
		first = strings.Trim(fields[0], "'\"，,。.;；—-()（）")
	}
	if skydiveLooksLikeBareRef(first) {
		return strings.ToLower(first), true
	}
	return "", false
}

func skydiveLooksLikeBareRef(s string) bool {
	if len(s) < 2 || (s[0] != 'e' && s[0] != 'E') {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func skydiveDSLClick(rest string) (skydiveToolCall, bool) {
	if ref, ok := skydiveDSLRefToken(rest); ok {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": ref}}, true
	}
	cleaned := strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(rest)
	parts := strings.Fields(cleaned)
	if len(parts) != 2 {
		return skydiveToolCall{}, false
	}
	p0 := strings.TrimPrefix(strings.TrimPrefix(parts[0], "x="), "X=")
	p1 := strings.TrimPrefix(strings.TrimPrefix(parts[1], "y="), "Y=")
	x, okX := skydiveDSLInt(p0)
	y, okY := skydiveDSLInt(p1)
	if !okX || !okY {
		return skydiveToolCall{}, false
	}
	return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": x, "y": y}}, true
}

// skydiveDSLPoint parses `point X Y ["label"]` (or unquoted trailing label)
// into a read-only skydive_point guidance call.
func skydiveDSLPoint(rest string) (skydiveToolCall, bool) {
	s := strings.TrimSpace(rest)
	if s == "" {
		return skydiveToolCall{}, false
	}
	// Extract the first two coordinate tokens, preserving any trailing label
	// text (quoted or unquoted).
	s = strings.TrimLeft(s, "(")
	var coords [2]int
	for i := 0; i < 2; i++ {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			return skydiveToolCall{}, false
		}
		end := strings.IndexAny(s, " \t,)")
		var tok string
		if end < 0 {
			tok = s
			s = ""
		} else {
			tok = s[:end]
			s = s[end:]
			if strings.HasPrefix(s, ")") {
				s = s[1:]
			}
		}
		tok = strings.TrimPrefix(strings.TrimPrefix(tok, "x="), "X=")
		tok = strings.TrimPrefix(strings.TrimPrefix(tok, "y="), "Y=")
		n, ok := skydiveDSLInt(tok)
		if !ok {
			return skydiveToolCall{}, false
		}
		coords[i] = n
	}
	labelRaw := strings.TrimSpace(strings.TrimLeft(s, ","))
	label := ""
	if labelRaw != "" {
		if unq, ok := skydiveDSLQuoted(labelRaw); ok {
			label = unq
		} else {
			label = labelRaw
		}
	}
	args := map[string]interface{}{"x": coords[0], "y": coords[1]}
	if label != "" {
		args["text"] = label
	}
	call := skydiveToolCall{Tool: "skydive_point", Args: args}
	if label != "" {
		call.Say = skydiveParseSay(label)
	}
	return call, true
}

func skydiveDSLScroll(rest string) (skydiveToolCall, bool) {
	switch strings.ToLower(strings.TrimSpace(rest)) {
	case "up":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": -3}}, true
	case "down":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}, true
	case "left":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": -3}}, true
	case "right":
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": 3}}, true
	}
	parts := strings.Fields(strings.ReplaceAll(rest, ",", " "))
	if len(parts) == 1 {
		if dy, ok := skydiveDSLInt(parts[0]); ok {
			return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": dy}}, true
		}
		return skydiveToolCall{}, false
	}
	if len(parts) == 2 {
		if n, ok := skydiveDSLInt(parts[1]); ok {
			switch strings.ToLower(parts[0]) {
			case "up":
				if n > 0 {
					n = -n
				}
				return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": n}}, true
			case "down":
				if n < 0 {
					n = -n
				}
				return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": n}}, true
			case "left":
				if n > 0 {
					n = -n
				}
				return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": n}}, true
			case "right":
				if n < 0 {
					n = -n
				}
				return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": n}}, true
			}
		}
		dx, okX := skydiveDSLInt(parts[0])
		dy, okY := skydiveDSLInt(parts[1])
		if okX && okY {
			return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": dx, "delta_y": dy}}, true
		}
	}
	return skydiveToolCall{}, false
}

// skydiveDSLQuoted decodes a double-quoted string supporting backslash
// escapes for n, backslash and double quote. Chinese curly double quotes
// (“...”) are normalized to ASCII double quotes. Anything else is an error.
func skydiveDSLQuoted(rest string) (string, bool) {
	if strings.HasPrefix(rest, "\u201c") && strings.HasSuffix(rest, "\u201d") {
		rest = "\"" + strings.TrimSuffix(strings.TrimPrefix(rest, "\u201c"), "\u201d") + "\""
	}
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
		case 'r':
			b.WriteByte(13)
		case 't':
			b.WriteByte(9)
		case 92:
			b.WriteByte(92)
		case 34:
			b.WriteByte(34)
		default:
			// Preserve literal backslash for Windows paths like "C:\马卡龙简历.docx"
			// or "C:\Users\...".
			b.WriteByte(92)
			b.WriteByte(body[i])
		}
	}
	return b.String(), true
}
