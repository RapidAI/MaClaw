package agent

import (
	"errors"
	"regexp"
	"strings"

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

var toolOutputRejectedToolNameRE = regexp.MustCompile(`(?i)tool\s+['"]([^'"]+)['"]`)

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
	return strings.Contains(lower, "arguments violate") &&
		(strings.Contains(lower, "required") || strings.Contains(lower, "schema"))
}

// toolOutputCorrectionPrompt builds the host correction that is appended to
// the conversation before the next model attempt. It names the rejected tool
// and the required arguments the request itself declared for that tool, so the
// model gets the same schema the validator used instead of a generic "retry".
func toolOutputCorrectionPrompt(err error, tools []map[string]interface{}) (string, bool) {
	rejected, ok := toolOutputSchemaRejection(err)
	if !ok {
		return "", false
	}
	// A provider message is normally the validator sentence, but a generic
	// wrapped error can carry a full body. Never paste an unbounded upstream
	// text into the model prompt.
	rejected = clipRunes(rejected, 500)
	toolName := ""
	if m := toolOutputRejectedToolNameRE.FindStringSubmatch(rejected); len(m) == 2 {
		toolName = strings.TrimSpace(m[1])
	}
	var b strings.Builder
	b.WriteString("[系统] 上一轮模型输出被模型服务端拒绝，任务并未失败：")
	b.WriteString(rejected)
	b.WriteString("。\n")
	if toolName != "" {
		b.WriteString("这表示你为工具 ")
		b.WriteString(toolName)
		b.WriteString(" 生成的 arguments 不是该工具 JSON Schema 接受的合法调用（缺少 required 必填字段、类型不符或不是 JSON 对象）。\n")
	} else {
		b.WriteString("这表示你上一轮生成的工具调用 arguments 不是工具 JSON Schema 接受的合法调用。\n")
	}
	required, known := toolSchemaRequiredArgs(tools, toolName)
	if known {
		if len(required) > 0 {
			b.WriteString("该工具在本次请求里声明的必填参数：")
			b.WriteString(strings.Join(required, "、"))
			b.WriteString("。\n")
		} else if toolName != "" {
			b.WriteString("该工具在本次请求里没有声明必填参数；arguments 必须是一个合法的 JSON 对象。\n")
		}
	} else if toolName != "" {
		b.WriteString("本次请求的 tools 列表里没有名为 ")
		b.WriteString(toolName)
		b.WriteString(" 的工具；请只使用本次请求实际提供的工具名。\n")
	}
	b.WriteString("请修正后重新发起工具调用：arguments 必须是 JSON 对象，并补齐该工具声明的全部必填字段。")
	if toolName != "" {
		b.WriteString("如果不需要再调用 ")
		b.WriteString(toolName)
		b.WriteString("，")
	}
	b.WriteString("就直接根据已有结果继续或给出结论；不要重复同样不合法的调用。")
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
		fnName, _ := fn["name"].(string)
		if !strings.EqualFold(strings.TrimSpace(fnName), name) {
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
