package agent

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// maxToolOutputRepairs bounds how many consecutive upstream tool-output
// rejections one RunLoop may turn into a corrective model round. The error
// is a model-output defect (the model's tool call did not satisfy the very
// schema the request declared), not an outage: the host feeds the validator's
// answer back and lets the model re-emit the call, instead of ending a long
// task on a single malformed call. After the budget is spent the loop falls
// through to the ordinary "LLM call failed" exit, so a model that cannot
// produce a valid call still ends with an honest error.
const maxToolOutputRepairs = 2

// toolOutputRejectedToolNameRE matches a quoted tool name in an upstream
// message. It is the fallback extraction: it names the tool without saying
// what was wrong with it ("Tool 'Glob' arguments violate 'required' at /").
//
// The capture is deliberately wide — a tool name may carry a separator the
// host does not know — and the paste-safety rule is applied afterwards, in
// sanitizeToolOutputName. What must never survive is a name carrying a line
// break or a fake system directive: the quoted text is upstream-controlled
// and is pasted into an instruction sentence.
var toolOutputRejectedToolNameRE = regexp.MustCompile(`(?i)\btool\s+['"]([^'"\n]{1,120})['"]`)

// toolOutputNameWording is one upstream wording family that says the model
// called a tool the request never declared.
//
// The wording decides whether the NAME was rejected; the name itself is read
// on a best-effort basis. Keeping the two apart is what makes the repair
// path fire for a name the host cannot read as one conservative token
// ("fs/read", "web fetch", "web_fetch()"): the turn must not die on a call
// the model could correct.
type toolOutputNameWording struct {
	// re matches the wording. Group 1 is a quoted name, group 2 a bare one.
	re *regexp.Regexp
	// requireNameLike makes the wording count only when the rejected name
	// looks like a tool name: quoted, or carrying a separator such as '_'.
	// "The tool registry was not found" complains about the registry of
	// tools, not about a tool the model called.
	requireNameLike bool
}

// toolOutputNameRejectionWordings are the upstream wordings that mean "the
// model called a tool this request never declared".
//
// The set is deliberately narrow. A request-level "unsupported tool" or
// "tool capability not enabled" is a different failure — the host asked for
// something the provider does not offer — and must not become a corrective
// model round; it would also change the retry decisions that llm_helper.go
// and loop.go make from the same classification.
var toolOutputNameRejectionWordings = []toolOutputNameWording{
	// "Model called undefined tool 'x'", "unknown tool name 'x'"
	{re: regexp.MustCompile(`(?i)\b(?:undefined|unknown|unrecognized|no\s+such)\s+tool(?:\s+name)?\s+(?:['"]([^'"\n]{1,120})['"]|([^\s'"\n]{1,120}))`)},
	// "no tool named 'x'", "no tool called 'x'"
	{re: regexp.MustCompile(`(?i)\bno\s+tool\s+(?:named|called)\s+(?:['"]([^'"\n]{1,120})['"]|([^\s'"\n]{1,120}))`)},
	// "invalid tool 'x'", "invalid tool: x"
	{re: regexp.MustCompile(`(?i)\binvalid\s+tool\s*(?:['"]([^'"\n]{1,120})['"]|[:=]?\s*([^\s'"\n]{1,120}))`)},
	// "tool 'x' not found", "tool x was not found"
	{re: regexp.MustCompile(`(?i)\btool\s+(?:['"]([^'"\n]{1,120})['"]|([^\s'"\n]{1,120}))\s+(?:(?:is|was|were|are)\s+)?not\s+found`), requireNameLike: true},
	// "Function 'x' does not exist"
	{re: regexp.MustCompile(`(?i)\bfunction\s+(?:['"]([^'"\n]{1,120})['"]|([^\s'"\n]{1,120}))\s+does\s+not\s+exist`), requireNameLike: true},
	// "Invalid parameter: 'messages[0].tool_calls[0].function.name': 'x'".
	// The path has to sit under tool_calls: an error on the request's own
	// tools[0].function.name declaration is not a defect of the output.
	{re: regexp.MustCompile(`(?i)\btool_calls\b[^\n]{0,120}?\.function\.name['"]?\s*[:=]\s*(?:['"]([^'"\n]{1,120})['"]|([^\s'"\n]{1,120}))`)},
}

// toolOutputRequestDeclarationErrorRE matches a request-level declaration
// error: the REQUEST itself carried a bad tool name ("Invalid parameter:
// 'tools[0].function.name': 'web_fetch'"). The model's output was never
// rejected, so it must not open a corrective round.
var toolOutputRequestDeclarationErrorRE = regexp.MustCompile(`(?i)\btools\[\d+\]\.function\.name\b`)

// toolOutputSafeNameRE is the shape a rejected tool name may have once it
// is pasted into an instruction sentence: letters and digits in any script,
// plus the separators a tool name uses ('.', '_', '-', '/'), optionally
// split once by a space ("web fetch"). A name carrying a line break, a
// bracket or a sentence's worth of words is upstream noise or an injection
// attempt and is not pasted at all.
var toolOutputSafeNameRE = regexp.MustCompile(`^[\p{L}\p{N}_.\-/]+(?: [\p{L}\p{N}_.\-/]+)?$`)

// toolOutputArgumentsComplaintRE matches the schema validator's own wording
// for a tool call whose ARGUMENTS are wrong. It decides which correction the
// model gets: blaming the arguments when the upstream blamed the name (or
// the other way round) sends the model down the wrong path, and the model
// that keeps the bad arguments just gets rejected again.
var toolOutputArgumentsComplaintRE = regexp.MustCompile(`(?i)arguments\s+violate|invalid\s+arguments|missing\s+required|required\s+argument`)

// toolOutputRejectedTool reads the rejected tool name out of an upstream
// message and reports whether the upstream rejected the tool NAME itself.
//
// The two answers are independent on purpose. The wording decides that the
// NAME was rejected; the name is read on a best-effort basis and may come
// back empty when the host cannot read it safely. A repairable rejection
// must never be lost because the name was unusual: that is the difference
// between a corrective round and a dead turn.
func toolOutputRejectedTool(msg string) (name string, nameRejected bool) {
	for _, wording := range toolOutputNameRejectionWordings {
		m := wording.re.FindStringSubmatch(msg)
		if len(m) < 2 {
			continue
		}
		candidate := ""
		quoted := false
		if m[1] != "" {
			candidate, quoted = m[1], true
		} else if len(m) > 2 {
			candidate = m[2]
		}
		if wording.requireNameLike && !quoted && !toolOutputNameLooksLikeTool(candidate) {
			// "The tool registry was not found" is about the registry of
			// tools, not about a tool the model called.
			continue
		}
		return sanitizeToolOutputName(candidate), true
	}
	// A quoted tool name without a name-rejection wording: the upstream
	// named a tool but said something else about it (the arguments).
	if m := toolOutputRejectedToolNameRE.FindStringSubmatch(msg); len(m) == 2 {
		return sanitizeToolOutputName(m[1]), false
	}
	return "", false
}

// toolOutputNameLooksLikeTool reports whether an unquoted name carries a
// separator a tool name uses ('.', '_', '-', '/'). A bare English noun in
// "the tool registry was not found" carries none.
func toolOutputNameLooksLikeTool(name string) bool {
	return strings.ContainsAny(name, "_.-/")
}

// sanitizeToolOutputName keeps a rejected tool name a single harmless token.
// The name comes from upstream text and is pasted into an instruction
// sentence, so line breaks and control characters must not survive it, and
// a name that does not look like a tool name at all is dropped rather than
// pasted.
func sanitizeToolOutputName(name string) string {
	name = strings.TrimSpace(name)
	// A model may send the call as an expression: "web_fetch()".
	name = strings.TrimSuffix(name, "()")
	name = strings.TrimSuffix(name, "[]")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || !toolOutputSafeNameRE.MatchString(name) {
		return ""
	}
	return clipRunes(name, 64)
}

// toolOutputArgumentsComplaint reports whether the upstream sentence blames
// the tool call's arguments.
func toolOutputArgumentsComplaint(msg string) bool {
	return toolOutputArgumentsComplaintRE.MatchString(msg)
}

// toolOutputSchemaRejection reports whether err is an upstream rejection of
// the model's generated tool-call output (as opposed to a transport failure,
// quota denial, or content filter). UpstreamModelError carries the provider's
// machine code when the error frame kept one; the text marker also covers
// gateways that put the code into the message only.
func toolOutputSchemaRejection(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var upstream *llm.UpstreamModelError
	if errors.As(err, &upstream) && upstream != nil {
		msg := strings.TrimSpace(upstream.Message)
		if toolOutputRejectionText(upstream.Code, msg) {
			if msg == "" {
				msg = "invalid_tool_output"
			}
			return msg, true
		}
		return "", false
	}
	// HTTPStatusError keeps its body out of Error() so logs stay clean. A
	// gateway that rejects the generated tool call with an HTTP status instead
	// of a 200 SSE error frame puts the same validator sentence in that body.
	var statusErr *llm.HTTPStatusError
	if errors.As(err, &statusErr) && statusErr != nil && len(statusErr.Body) > 0 {
		msg, code := llm.UpstreamModelErrorText(statusErr.Body)
		if msg == "" {
			msg = strings.TrimSpace(string(statusErr.Body))
		}
		if toolOutputRejectionText(code, msg) {
			if strings.TrimSpace(msg) == "" {
				msg = "invalid_tool_output"
			}
			return msg, true
		}
		return "", false
	}
	text := strings.TrimSpace(err.Error())
	if toolOutputRejectionText("", text) {
		return text, true
	}
	return "", false
}

func toolOutputRejectionText(code, msg string) bool {
	if toolOutputRequestDeclarationErrorRE.MatchString(msg) {
		// The request itself carried a bad tool declaration. The model's
		// output was never rejected, so a corrective round would only send
		// it back to the same call.
		return false
	}
	if strings.EqualFold(strings.TrimSpace(code), "invalid_tool_output") {
		return true
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "invalid_tool_output") {
		return true
	}
	// "Tool 'Glob' arguments violate 'required' at /" is the schema
	// validator's own wording for a generated tool call that misses a
	// required argument at the root object.
	if strings.Contains(lower, "arguments violate") &&
		(strings.Contains(lower, "required") || strings.Contains(lower, "schema")) {
		return true
	}
	// "Model called undefined tool 'x'" is the validator rejecting the tool
	// NAME. A gateway may answer that with a plain numeric code, so the
	// wording itself has to carry the classification.
	_, nameRejected := toolOutputRejectedTool(msg)
	return nameRejected
}

// toolOutputCorrectionPrompt builds the host correction that is appended to
// the conversation before the next model attempt. It names the rejected tool
// and the required arguments the request itself declared for that tool, so the
// model gets the same schema the validator used instead of a generic "retry".
// A rejection about the tool NAME — the model called a tool the request never
// declared — gets its own correction: the arguments were fine, so telling the
// model to fix them would send it down the wrong path.
func toolOutputCorrectionPrompt(err error, tools []map[string]interface{}) (string, bool) {
	rejected, ok := toolOutputSchemaRejection(err)
	if !ok {
		return "", false
	}
	// A provider message is normally the validator sentence, but a generic
	// wrapped error can carry a full body. Never paste an unbounded upstream
	// text into the model prompt.
	rejected = clipRunes(rejected, 500)
	toolName, nameRejectedWording := toolOutputRejectedTool(rejected)
	// The upstream's own wording decides which defect it is. Only when the
	// upstream says nothing specific do we infer from the rendered list, and
	// never against an explicit complaint about the arguments: telling the
	// model that its arguments were fine when the upstream just said they
	// were not makes it repeat the same rejected call.
	argumentsComplaint := toolOutputArgumentsComplaint(rejected)
	declared := toolName != "" && toolNameDeclared(tools, toolName)
	nameRejected := nameRejectedWording ||
		(!argumentsComplaint && len(tools) > 0 && toolName != "" && !declared)
	var b strings.Builder
	b.WriteString("[系统] 上一轮模型输出被模型服务端拒绝，任务并未失败：")
	b.WriteString(rejected)
	b.WriteString("。\n")
	if nameRejected {
		if toolName != "" {
			b.WriteString("这表示你调用的工具名 ")
			b.WriteString(toolName)
			if len(tools) > 0 && !declared {
				b.WriteString(" 不在本次请求提供的工具列表里")
			} else {
				// The upstream tool set and this host's surface disagree. Do not
				// claim the name is missing from our list — it is not.
				b.WriteString(" 上游不接受")
			}
		} else {
			// The upstream named no tool the host can read safely. The
			// rejection still stands: point the model at the tools this
			// request really offered.
			b.WriteString("这表示上游不接受你调用的工具名")
		}
		b.WriteString("——这不是 arguments 写法的问题，不需要改参数。\n")
		listHint := "请只使用本次请求实际提供的工具名重新发起调用。"
		if names, truncated := declaredToolNames(tools); len(names) > 0 {
			b.WriteString("本次请求实际提供的工具名：")
			b.WriteString(strings.Join(names, "、"))
			if truncated {
				b.WriteString("（只列出了其中一部分）")
				listHint = "请只使用上面列出的工具名重新发起调用（列表已截断，取其中与任务最相关的一个）。"
			} else {
				listHint = "请只使用上面列出的工具名重新发起调用。"
			}
			b.WriteString("。\n")
		}
		if base, ok := baseToolNameSuggestion(tools, toolName); ok {
			b.WriteString("你要找的多半是 ")
			b.WriteString(base)
			b.WriteString("：请直接改用这个名字调用。\n")
		}
		b.WriteString(listHint)
		if toolName != "" {
			b.WriteString("如果不需要再调用 ")
			b.WriteString(toolName)
			b.WriteString("，")
		}
		b.WriteString("就直接根据已有结果继续或给出结论；不要重复同样不合法的调用。")
		return b.String(), true
	}
	if toolName != "" {
		b.WriteString("这表示你为工具 ")
		b.WriteString(toolName)
		b.WriteString(" 生成的 arguments 不是该工具 JSON Schema 接受的合法调用（缺少 required 必填字段、类型不符或不是 JSON 对象）。\n")
	} else {
		b.WriteString("这表示你上一轮生成的工具调用 arguments 不是工具 JSON Schema 接受的合法调用。\n")
	}
	required, known := toolSchemaRequiredArgs(tools, toolName)
	switch {
	case known && len(required) > 0:
		b.WriteString("该工具在本次请求里声明的必填参数：")
		b.WriteString(strings.Join(required, "、"))
		b.WriteString("。\n")
		b.WriteString("请修正后重新发起工具调用：arguments 必须是 JSON 对象，并补齐该工具声明的全部必填字段。")
	case known:
		if toolName != "" {
			b.WriteString("该工具在本次请求里没有声明必填参数；arguments 必须是一个合法的 JSON 对象。\n")
		}
		b.WriteString("请修正后重新发起工具调用：arguments 必须是 JSON 对象。")
	case toolName != "":
		// The upstream blamed the ARGUMENTS of a tool this request never
		// offered. Two facts have to reach the model together: the upstream's
		// own complaint (its wording decides what it accepts next) and the
		// fact that this host cannot call that tool at all. Telling the model
		// to fix the arguments of a tool it cannot call reproduces the
		// rejected call, and asking it to satisfy a schema it never saw
		// contradicts the upstream. The complaint stays; only the actionable
		// part is corrected.
		b.WriteString("上游拒绝的是工具 ")
		b.WriteString(toolName)
		b.WriteString(" 的 arguments。")
		b.WriteString("但本次请求的 tools 列表里没有名为 ")
		b.WriteString(toolName)
		b.WriteString(" 的工具：修它的参数不会通过，请改用本次请求实际提供的工具名重新发起调用。\n")
		if names, truncated := declaredToolNames(tools); len(names) > 0 {
			b.WriteString("本次请求实际提供的工具名：")
			b.WriteString(strings.Join(names, "、"))
			if truncated {
				b.WriteString("（只列出了其中一部分）")
			}
			b.WriteString("。\n")
			if base, ok := baseToolNameSuggestion(tools, toolName); ok {
				b.WriteString("你要找的多半是 ")
				b.WriteString(base)
				b.WriteString("：请直接改用这个名字调用，并按它声明的 schema 给出参数。\n")
			}
			b.WriteString("请改用上面列出的工具名重新发起工具调用：arguments 必须是 JSON 对象。")
		} else {
			b.WriteString("请只调用请求中真实存在的工具重新发起工具调用：arguments 必须是 JSON 对象。")
		}
	default:
		b.WriteString("请修正后重新发起工具调用：arguments 必须是 JSON 对象，并补齐该工具声明的全部必填字段。")
	}
	if toolName != "" {
		b.WriteString("如果不需要再调用 ")
		b.WriteString(toolName)
		b.WriteString("，")
	}
	b.WriteString("就直接根据已有结果继续或给出结论；不要重复同样不合法的调用。")
	return b.String(), true
}

// toolNameDeclared reports whether the request actually offered a tool
// with this name.
func toolNameDeclared(tools []map[string]interface{}, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, t := range tools {
		if strings.EqualFold(toolDefName(t), name) {
			return true
		}
	}
	return false
}

// declaredToolNames lists the tool names this request offered. The list is
// bounded by characters rather than by count: a long catalog must still name
// the tools the model is most likely to reach for, and a truncated list has
// to say so instead of looking complete.
func declaredToolNames(tools []map[string]interface{}) (names []string, truncated bool) {
	const budget = 600
	used := 0
	for _, t := range tools {
		name := toolDefName(t)
		if name == "" {
			continue
		}
		if used+len(name) > budget {
			return names, true
		}
		used += len(name)
		names = append(names, name)
	}
	return names, false
}

// baseToolNameSuggestion maps a qualified name the model invented
// ("web_fetch.web_fetch") back onto a tool the request really declared
// ("web_fetch"). Models reach for the namespace.tool form when they expect
// an MCP-style catalog, so the flat name is usually the one they meant.
func baseToolNameSuggestion(tools []map[string]interface{}, name string) (string, bool) {
	name = strings.TrimSpace(name)
	idx := strings.LastIndex(name, ".")
	if idx <= 0 || idx == len(name)-1 {
		return "", false
	}
	base := strings.TrimSpace(name[idx+1:])
	if base == "" || strings.EqualFold(base, name) {
		return "", false
	}
	if !toolNameDeclared(tools, base) {
		return "", false
	}
	return base, true
}

// toolOutputUserFacingMessage turns the upstream tool-output rejection into
// a sentence the person can act on: which tool name the model reached for,
// and which names the request actually offered. The raw upstream text plus
// the endpoint URL names neither, and the upstream sentence is kept so no
// detail is lost.
//
// The sentence blames what the upstream blamed. A rejected tool NAME and
// rejected ARGUMENTS are different failures, and an operator who reads "the
// tool name was refused" for an arguments problem looks in the wrong place.
func toolOutputUserFacingMessage(err error, tools []map[string]interface{}) (string, bool) {
	rejected, ok := toolOutputSchemaRejection(err)
	if !ok {
		return "", false
	}
	names, _ := declaredToolNames(tools)
	if len(names) == 0 {
		return "", false
	}
	name, nameRejected := toolOutputRejectedTool(rejected)
	var b strings.Builder
	switch {
	case nameRejected && name != "":
		b.WriteString("模型调用了上游不接受的工具名 ")
		b.WriteString(name)
		b.WriteString("。")
	case nameRejected:
		b.WriteString("模型调用了上游不接受的工具名。")
	case name != "":
		b.WriteString("模型为工具 ")
		b.WriteString(name)
		b.WriteString(" 生成的参数未被上游接受。")
		if !toolNameDeclared(tools, name) {
			// The model reached for a tool this request never offered. The
			// operator has to see that too, or the failure reads as a schema
			// problem of a tool that does not exist here.
			b.WriteString("该工具不在本次请求实际提供的工具名中。")
		}
	default:
		b.WriteString("上游拒绝了这轮生成的工具调用参数。")
	}
	b.WriteString("本次请求实际提供的工具名：")
	b.WriteString(strings.Join(names, "、"))
	b.WriteString("。（上游原文：")
	b.WriteString(clipRunes(rejected, 300))
	b.WriteString("）")
	return b.String(), true
}

// toolSchemaRequiredArgs reads the required argument names of the named tool
// from the tool definitions actually rendered for the request. The second
// result reports whether the tool was found at all.
func toolSchemaRequiredArgs(tools []map[string]interface{}, name string) ([]string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	for _, t := range tools {
		// OpenAI wrapper shape {"type":"function","function":{...}} and
		// the legacy flat {"name":...,"parameters":...} shape are both
		// accepted, matching tooldef.Name.
		fn := t
		if wrapped, ok := t["function"].(map[string]interface{}); ok && wrapped != nil {
			fn = wrapped
		}
		if !strings.EqualFold(toolDefName(t), name) {
			continue
		}
		params, _ := fn["parameters"].(map[string]interface{})
		if params == nil {
			return nil, true
		}
		switch req := params["required"].(type) {
		case []string:
			return append([]string(nil), req...), true
		case []interface{}:
			out := make([]string, 0, len(req))
			for _, item := range req {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out, true
		case nil:
			return nil, true
		}
		return nil, true
	}
	return nil, false
}
