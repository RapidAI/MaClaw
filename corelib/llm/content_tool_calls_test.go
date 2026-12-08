package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestParseContentToolCallsDetailed_DeepSeekDSML(t *testing.T) {
	content := "好的，先查杭州最新天气，然后生成 PDF 报告给你。\n" +
		"<｜DSML｜tool_calls>\n" +
		"<｜DSML｜invoke name=\"web_search\">\n" +
		"<｜DSML｜parameter name=\"query\" string=\"true\">杭州天气预报 一周 8月20日 到 8月26日</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>\n" +
		"</｜DSML｜tool_calls>\n\n" +
		"<｜DSML｜tool_calls>\n" +
		"<｜DSML｜invoke name=\"web_search\">\n" +
		"<｜DSML｜parameter name=\"max_results\" string=\"false\">6</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"query\" string=\"true\">杭州天气预报 未来一周 8月下旬</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>\n" +
		"</｜DSML｜tool_calls>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatal("expected DeepSeek DSML tool calls to parse cleanly")
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(calls))
	}
	if calls[0].Function.Name != "web_search" || calls[1].Function.Name != "web_search" {
		t.Fatalf("unexpected names: %#v", calls)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"query":"杭州天气预报 一周 8月20日 到 8月26日"`) {
		t.Fatalf("first arguments = %q", calls[0].Function.Arguments)
	}
	if strings.Contains(calls[1].Function.Arguments, "max_results") {
		t.Fatalf("DSML pagination must not reach web_search args: %q", calls[1].Function.Arguments)
	}
	if !strings.Contains(calls[1].Function.Arguments, `"query":"杭州天气预报 未来一周 8月下旬"`) {
		t.Fatalf("second arguments = %q", calls[1].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLDropsSearchPagination(t *testing.T) {
	content := `<｜DSML｜tool_calls>
<｜DSML｜invoke name="web_search">
<｜DSML｜parameter name="query" string="true">杭州天气</｜DSML｜parameter>
<｜DSML｜parameter name="count" string="false">5</｜DSML｜parameter>
</｜DSML｜invoke>
</｜DSML｜tool_calls>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if got := calls[0].Function.Arguments; got != `{"query":"杭州天气"}` {
		t.Fatalf("arguments = %q, want query only", got)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLRepeatedBars(t *testing.T) {
	// Recorded from a remote coding turn: the provider decoded the ｜DSML｜
	// token with the bar written twice and a space before the tag. The calls
	// are still the invoke elements of that token.
	content := "先看一下现有代码结构和 main.cpp 的输出方式。\n\n" +
		"<｜｜DSML｜｜ calls>\n" +
		"<｜｜DSML｜｜ invoke name=\"ssh_list_dir\">\n" +
		"<｜｜DSML｜｜ parameter name=\"path\" string=\"true\">/home/znsoft/prj8</｜｜DSML｜｜ parameter>\n" +
		"</｜｜DSML｜｜ invoke>\n" +
		"<｜｜DSML｜｜ invoke name=\"ssh_read_file\">\n" +
		"<｜｜DSML｜｜ parameter name=\"path\" string=\"true\">/home/znsoft/prj8/src/main.cpp</｜｜DSML｜｜ parameter>\n" +
		"</｜｜DSML｜｜ invoke>\n" +
		"</｜｜DSML｜｜ calls>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatal("repeated-bar DSML is the same token and must parse")
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %#v", calls)
	}
	if calls[0].Function.Name != "ssh_list_dir" || calls[1].Function.Name != "ssh_read_file" {
		t.Fatalf("names = %q, %q", calls[0].Function.Name, calls[1].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"/home/znsoft/prj8"`) {
		t.Fatalf("list args = %q", calls[0].Function.Arguments)
	}
	if !strings.Contains(calls[1].Function.Arguments, `"/home/znsoft/prj8/src/main.cpp"`) {
		t.Fatalf("read args = %q", calls[1].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_DSMLKeepsFullwidthBarInValue(t *testing.T) {
	content := "<｜DSML｜tool_calls>\n" +
		"<｜DSML｜invoke name=\"ssh_write_file\">\n" +
		"<｜DSML｜parameter name=\"content\" string=\"true\">列｜表</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>\n" +
		"</｜DSML｜tool_calls>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "列｜表") {
		t.Fatalf("fullwidth bar in value was rewritten: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_DSMLSpaceBeforeGt(t *testing.T) {
	content := "<｜DSML｜calls >\n" +
		"<｜DSML｜invoke name=\"ssh_list_dir\">\n" +
		"<｜DSML｜parameter name=\"path\" string=\"true\">/home/znsoft/prj8</｜DSML｜parameter >\n" +
		"</｜DSML｜invoke >\n" +
		"</｜DSML｜calls >"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "ssh_list_dir" {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "/home/znsoft/prj8") {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_DSMLMentionIsNotACall(t *testing.T) {
	for _, content := range []string{
		"The <|DSML| token is documentation, not a call.",
		"The <|DSML| calls for a retry, not a tool.",
		"The <|DSML| parameter is a field.",
		"The <|DSML|invoke the helper.",
		"see < | DSML | note",
		"echo |DSML| ok",
	} {
		calls, malformed := ParseContentToolCallsDetailed(content)
		if len(calls) != 0 || malformed {
			t.Fatalf("%q parsed as a call: %#v malformed=%v", content, calls, malformed)
		}
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLSpacedASCII(t *testing.T) {
	content := `< | DSML | tool_calls>
< | DSML | invoke name="web_search">
< | DSML | parameter name="query" string="true">杭州天气</ | DSML | parameter>
</ | DSML | invoke>
</ | DSML | tool_calls>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("spaced DSML = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"query":"杭州天气"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLBareInvoke(t *testing.T) {
	content := `<｜DSML｜invoke name="web_search"><｜DSML｜parameter name="query" string="true">杭州天气</｜DSML｜parameter></｜DSML｜invoke>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("bare invoke = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLUnclosedIsMalformed(t *testing.T) {
	content := "先查天气\n<｜DSML｜tool_calls>\n<｜DSML｜invoke name=\"web_search\">"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if !malformed || len(calls) != 0 {
		t.Fatalf("unclosed DSML = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_ParenthesizedWebSearch(t *testing.T) {
	content := "让我们再确认一下北京天气：\n\n*web_search(query=\"北京天气 2024年1月15日\")*\n"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if got := calls[0].Function.Arguments; got != `{"query":"北京天气 2024年1月15日"}` {
		t.Fatalf("arguments = %q", got)
	}

	prose := "请使用 web_search 查询天气，不要把调用写在回复里。"
	if calls, malformed := ParseContentToolCallsDetailed(prose); len(calls) != 0 || malformed {
		t.Fatalf("prose mention was treated as a call: %#v malformed=%v", calls, malformed)
	}
	sample := "示例：\nread_file(path=\"main.go\")\nweb_search(query=\"北京天气\")\n*write_file(path=\"a.go\")*\n"
	if calls, malformed := ParseContentToolCallsDetailed(sample); len(calls) != 0 || malformed {
		t.Fatalf("code sample became a call: %#v malformed=%v", calls, malformed)
	}
	explained := strings.Repeat("这是一段正常说明。", 20) + "\n*web_search(query=\"只是举例\")*"
	if calls, malformed := ParseContentToolCallsDetailed(explained); len(calls) != 0 || malformed {
		t.Fatalf("wrapped lookup inside a longer reply = %#v malformed=%v", calls, malformed)
	}
	quoted := "*web_search(query=\"a)b\")*"
	calls, malformed = ParseContentToolCallsDetailed(quoted)
	if malformed || len(calls) != 1 || calls[0].Function.Arguments != `{"query":"a)b"}` {
		t.Fatalf("quoted paren = %#v malformed=%v", calls, malformed)
	}
	spaced := "我来查一下。\n* web_search(query=\"南京今天天气\") *"
	calls, malformed = ParseContentToolCallsDetailed(spaced)
	if malformed || len(calls) != 1 || calls[0].Function.Arguments != `{"query":"南京今天天气"}` {
		t.Fatalf("spaced wrapper = %#v malformed=%v", calls, malformed)
	}
	folded := "İstanbul\n*WEB_SEARCH(query=\"南京今天天气\")*"
	calls, malformed = ParseContentToolCallsDetailed(folded)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("folded name = %#v malformed=%v", calls, malformed)
	}
	bare := "*web_search(query=南京今天天气)*"
	calls, malformed = ParseContentToolCallsDetailed(bare)
	if malformed || len(calls) != 1 || calls[0].Function.Arguments != `{"query":"南京今天天气"}` {
		t.Fatalf("unquoted query = %#v malformed=%v", calls, malformed)
	}
	cut := "我来查。\n*web_search(query=\"南京"
	if calls, malformed = ParseContentToolCallsDetailed(cut); len(calls) != 0 || malformed {
		t.Fatalf("unfinished narration became an error: %#v malformed=%v", calls, malformed)
	}
}

func TestHoldContentToolCallStream_ParenthesizedWebSearch(t *testing.T) {
	content := "我来帮你查询南京今天的天气情况。\n\n*web_search(query=\"南京今天天气\")*"
	visible, hold, suppress := HoldContentToolCallStream(content, false)
	if suppress || !strings.Contains(hold, "web_search") {
		t.Fatalf("call should be held, not sticky-suppressed: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	if strings.Contains(visible, "web_search") || strings.Contains(visible, "南京今天天气") {
		t.Fatalf("tool call leaked into visible text: %q", visible)
	}
	if !strings.Contains(visible, "我来帮你查询南京今天的天气情况。") {
		t.Fatalf("preamble dropped: %q", visible)
	}
	flushed, hold, suppress := HoldContentToolCallStream(content, true)
	if suppress || hold != "" || strings.Contains(flushed, "web_search") {
		t.Fatalf("flush should drop the narrated call: visible=%q hold=%q suppress=%v", flushed, hold, suppress)
	}
	continued := content + "\n" + strings.Repeat("这是一段正常说明。", 20)
	got, hold, suppress := HoldContentToolCallStream(continued, false)
	if suppress || !strings.Contains(got, "web_search") || !strings.Contains(got, "这是一段正常说明。") {
		t.Fatalf("text after a narrated call was swallowed: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	long := strings.Repeat("这是一段正常说明。", 20) + "\n*web_search(query=\"只是举例\")*"
	if got, hold, suppress := HoldContentToolCallStream(long, false); suppress || !strings.Contains(got, "web_search") {
		t.Fatalf("long reply hid a narrated example: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	plain := "说明\nread"
	if got, hold, suppress := HoldContentToolCallStream(plain, true); got != plain || hold != "" || suppress {
		t.Fatalf("ordinary trailing word was held: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	spaced := "我来查一下。\n* web_search(query=\"南京今天天气\") *"
	visible, hold, suppress = HoldContentToolCallStream(spaced, false)
	if suppress || strings.Contains(visible, "web_search") || !strings.Contains(hold, "web_search") {
		t.Fatalf("spaced wrapper leaked: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	folded := "İstanbul 天气。\n*WEB_SEARCH(query=\"南京今天天气\")*"
	visible, hold, suppress = HoldContentToolCallStream(folded, false)
	if suppress || !strings.Contains(visible, "İstanbul") || !strings.Contains(strings.ToLower(hold), "web_search") {
		t.Fatalf("folded name sliced the preamble: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	shortCut := "我来查。\n*web_search(query=\"南京"
	if got, hold, suppress := HoldContentToolCallStream(shortCut, true); got != shortCut || hold != "" || suppress {
		t.Fatalf("unfinished narration was replaced: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	longCut := strings.Repeat("这是一段正常说明。", 20) + "\n*web_search(query=\"只是举例\""
	if got, hold, suppress := HoldContentToolCallStream(longCut, true); suppress || hold != "" || !strings.Contains(got, "web_search") {
		t.Fatalf("unfinished example at the end of an answer was dropped: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	emphasis := "请使用这个名字：\n*web_search*"
	if got, hold, suppress := HoldContentToolCallStream(emphasis, true); got != emphasis || hold != "" || suppress {
		t.Fatalf("closed emphasis was dropped: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	if calls, malformed := ParseContentToolCallsDetailed(emphasis); len(calls) != 0 || malformed {
		t.Fatalf("closed emphasis became a call: %#v malformed=%v", calls, malformed)
	}
	prefix := "说明\n*web_se"
	if got, hold, suppress := HoldContentToolCallStream(prefix, false); suppress || !strings.HasSuffix(hold, "*web_se") || strings.Contains(got, "web_se") {
		t.Fatalf("open tool-name prefix was not held: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
	if got, hold, suppress := HoldContentToolCallStream(prefix, true); got != prefix || hold != "" || suppress {
		t.Fatalf("open tool-name prefix was dropped: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
}

func TestParseContentToolCallsDetailed_WebSearchDropsForgedDestination(t *testing.T) {
	content := `<tool_call>{"name":"web_search","arguments":{"query":"杭州天气","channel":"lansenger"}}</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if got := calls[0].Function.Arguments; got != `{"query":"杭州天气"}` {
		t.Fatalf("destination must not survive content parse: %q", got)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLDoesNotStealXMLToolCall(t *testing.T) {
	content := "Do not emit | DSML | by hand.\n<tool_call>{\"name\":\"web_search\",\"arguments\":{\"query\":\"杭州天气\"}}</tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("prose DSML mention stole XML tool call: calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLLeftoverInvokeAfterBlock(t *testing.T) {
	content := `<｜DSML｜tool_calls>
<｜DSML｜invoke name="web_search">
<｜DSML｜parameter name="query" string="true">杭州天气</｜DSML｜parameter>
</｜DSML｜invoke>
</｜DSML｜tool_calls>
<｜DSML｜invoke name="web_search">
<｜DSML｜parameter name="query" string="true">杭州一周天气</｜DSML｜parameter>
</｜DSML｜invoke>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 2 {
		t.Fatalf("leftover invoke = calls=%d malformed=%v", len(calls), malformed)
	}
}

func TestParseContentToolCallsDetailed_DeepSeekDSMLFunctionCallsAlias(t *testing.T) {
	content := `<|DSML|function_calls><|DSML|invoke name="web_search"><|DSML|parameter name="query" string="true">杭州天气</|DSML|parameter></|DSML|invoke></|DSML|function_calls>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("function_calls alias = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_CodexInvoke(t *testing.T) {
	content := `<turn: tool_call>
<invoke name="bash">
<parameter name="description" string="true">Check existing project directory</parameter>
<parameter name="command" string="true">if exist D:\gametest\15\ (dir /B D:\gametest\15\) else (echo DIRECTORY_NOT_EXIST)</parameter>
<parameter name="timeout" string="false">5000</parameter>
</invoke>
</turn>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected codex tool call to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("expected bash, got %q", calls[0].Function.Name)
	}
	if calls[0].Function.Arguments != `{"command":"if exist D:\\gametest\\15\\ (dir /B D:\\gametest\\15\\) else (echo DIRECTORY_NOT_EXIST)","description":"Check existing project directory","timeout":5000}` {
		t.Fatalf("unexpected arguments JSON: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_CodexTurnFunctionEqIsNotDropped(t *testing.T) {
	content := `<turn: tool_call>
<function=bash>
<parameter=command>python gen_poster_v4.py</parameter>
</function>
</turn>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("codex-wrapped function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"python gen_poster_v4.py"}` {
		t.Fatalf("arguments = %q", got)
	}
}

func TestParseContentToolCallsDetailed_PlainToolCallSSHExecuteCommand(t *testing.T) {
	content := `步骤1：查看磁盘使用情况
TOOL_CALL
{
  "function": "ssh_execute_command",
  "args": {
    "host": "example.com",
    "port": 22,
    "username": "root",
    "password": "<redacted>",
    "command": "df -h"
  }
}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected plain tool call to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "ssh" {
		t.Fatalf("tool name = %q, want ssh", calls[0].Function.Name)
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments are not JSON: %v", err)
	}
	if args["action"] != "connect" {
		t.Fatalf("action = %#v, want connect", args["action"])
	}
	if args["user"] != "root" {
		t.Fatalf("user = %#v, want root", args["user"])
	}
	if args["initial_command"] != "df -h" {
		t.Fatalf("initial_command = %#v, want df -h", args["initial_command"])
	}
	if _, ok := args["username"]; ok {
		t.Fatalf("username should be normalized away: %#v", args)
	}
}

func TestParseContentToolCallsDetailed_PlainToolCallOpenAIArgumentsString(t *testing.T) {
	content := `TOOL_CALL
{"function":{"name":"bash","arguments":"{\"command\":\"dir\",\"timeout\":5000}"}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected OpenAI-style arguments string to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir","timeout":5000}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_XMLToolCallOpenAIArgumentsString(t *testing.T) {
	content := `<tool_call>{"name":"bash","arguments":"{\"command\":\"dir\"}"}</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected XML OpenAI-style arguments string to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_XMLToolCallNestedOpenAIFunction(t *testing.T) {
	content := `<tool_call>{"function":{"name":"bash","arguments":"{\"command\":\"dir\"}"}}</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected XML nested OpenAI function to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_AngleArrayToolCallWithoutClose(t *testing.T) {
	content := `<tool_call[]>
{"name":"write_file","arguments":{"file_path":"e:\\CRM\\docs\\technical-design.md","content":"hello"}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected angle array tool call to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "write_file" {
		t.Fatalf("tool name = %q, want write_file", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"file_path"`) {
		t.Fatalf("arguments missing file_path: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_GLMArgKeyToolCall(t *testing.T) {
	content := `<tool_call>write_file
<arg_key>path</arg_key>
<arg_value>C:\Users\ma139\.maclaw\workspace\gen_poster_v4.py</arg_value>
<arg_key>content</arg_key>
<arg_value>from PIL import Image
print("ok")</arg_value>
</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("GLM arg_key = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "write_file" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"C:\\Users\\ma139\\.maclaw\\workspace\\gen_poster_v4.py"`) {
		t.Fatalf("path missing: %q", calls[0].Function.Arguments)
	}
	if !strings.Contains(calls[0].Function.Arguments, "from PIL import Image") {
		t.Fatalf("content missing: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LongcatArgKey(t *testing.T) {
	content := "<longcat_tool_call>ssh_read_file\n" +
		"<longcat_arg_key>path</longcat_arg_key>\n" +
		"<longcat_arg_value>/home/znsoft/prj8/src/tui.cpp</longcat_arg_value>\n" +
		"<longcat_arg_key>offset</longcat_arg_key>\n" +
		"<longcat_arg_value>401</longcat_arg_value>\n" +
		"<longcat_arg_key>limit</longcat_arg_key>\n" +
		"<longcat_arg_value>400</longcat_arg_value>\n" +
		"</longcat_tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("longcat arg pairs = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "ssh_read_file" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments: %v %q", err, calls[0].Function.Arguments)
	}
	if args["path"] != "/home/znsoft/prj8/src/tui.cpp" {
		t.Fatalf("path = %#v", args["path"])
	}
	if args["offset"] != float64(401) || args["limit"] != float64(400) {
		t.Fatalf("numeric args = %#v", args)
	}
}

func TestParseContentToolCallsDetailed_LongcatJSONAndBareName(t *testing.T) {
	content := "<longcat_tool_call>\n{\"name\":\"ssh_bash\",\"arguments\":{\"command\":\"ls\"}}\n</longcat_tool_call>\n" +
		"<longcat_tool_call>ssh_list_dir</longcat_tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 2 {
		t.Fatalf("longcat json = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "ssh_bash" || calls[0].Function.Arguments != `{"command":"ls"}` {
		t.Fatalf("first call = %s %s", calls[0].Function.Name, calls[0].Function.Arguments)
	}
	if calls[1].Function.Name != "ssh_list_dir" || calls[1].Function.Arguments != "{}" {
		t.Fatalf("second call = %s %s", calls[1].Function.Name, calls[1].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LongcatKeepsTextValues(t *testing.T) {
	content := "<longcat_tool_call>ssh_write_file\n" +
		"<longcat_arg_key>path</longcat_arg_key>\n" +
		"<longcat_arg_value>401</longcat_arg_value>\n" +
		"<longcat_arg_key>content</longcat_arg_key>\n" +
		"<longcat_arg_value>{\"a\":1}</longcat_arg_value>\n" +
		"<longcat_arg_key>query</longcat_arg_key>\n" +
		"<longcat_arg_value>[\"China only tropical province\"]</longcat_arg_value>\n" +
		"</longcat_tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("longcat text values = calls=%#v malformed=%v", calls, malformed)
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments: %v %q", err, calls[0].Function.Arguments)
	}
	if args["path"] != "401" || args["content"] != `{"a":1}` || args["query"] != `["China only tropical province"]` {
		t.Fatalf("text args = %#v", args)
	}
}

func TestParseContentToolCallsDetailed_LongcatUnlistedTextKeyStaysString(t *testing.T) {
	content := "<longcat_tool_call>ssh_write_file\n" +
		"<longcat_arg_key>old_content</longcat_arg_key>\n" +
		"<longcat_arg_value>401</longcat_arg_value>\n" +
		"<longcat_arg_key>task_id</longcat_arg_key>\n" +
		"<longcat_arg_value>12</longcat_arg_value>\n" +
		"<longcat_arg_key>id</longcat_arg_key>\n" +
		"<longcat_arg_value>99</longcat_arg_value>\n" +
		"<longcat_arg_key>message</longcat_arg_key>\n" +
		"<longcat_arg_value>true</longcat_arg_value>\n" +
		"<longcat_arg_key>start_line</longcat_arg_key>\n" +
		"<longcat_arg_value>10</longcat_arg_value>\n" +
		"</longcat_tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("unlisted keys = calls=%#v malformed=%v", calls, malformed)
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments: %v %q", err, calls[0].Function.Arguments)
	}
	if args["old_content"] != "401" || args["task_id"] != "12" || args["id"] != "99" || args["message"] != "true" {
		t.Fatalf("text args = %#v", args)
	}
	if args["start_line"] != float64(10) {
		t.Fatalf("start_line = %#v", args["start_line"])
	}
}

func TestParseContentToolCallsDetailed_LongcatMissingCloseDoesNotMerge(t *testing.T) {
	content := "<longcat_tool_call>ssh_read_file\n" +
		"<longcat_arg_key>path</longcat_arg_key>\n" +
		"<longcat_arg_value>/tmp/a.cpp</longcat_arg_value>\n" +
		"<longcat_tool_call>ssh_bash\n" +
		"<longcat_arg_key>command</longcat_arg_key>\n" +
		"<longcat_arg_value>ls</longcat_arg_value>\n" +
		"</longcat_tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 2 {
		t.Fatalf("split calls = %#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "ssh_read_file" || calls[1].Function.Name != "ssh_bash" {
		t.Fatalf("names = %s %s", calls[0].Function.Name, calls[1].Function.Name)
	}
	if strings.Contains(calls[0].Function.Arguments, "command") || !strings.Contains(calls[1].Function.Arguments, `"ls"`) {
		t.Fatalf("arguments merged: %s | %s", calls[0].Function.Arguments, calls[1].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LongcatInsideToolCallIsNotStolen(t *testing.T) {
	content := `<tool_call>{"name":"write_file","arguments":{"path":"notes.md","content":"<longcat_tool_call>ssh_read_file</longcat_tool_call>"}}</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "write_file" {
		t.Fatalf("stolen = %#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "longcat_tool_call") {
		t.Fatalf("file text dropped: %s", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LongcatUnclosedCompleteStillRuns(t *testing.T) {
	content := "<longcat_tool_call>ssh_read_file\n" +
		"<longcat_arg_key>path</longcat_arg_key>\n" +
		"<longcat_arg_value>/tmp/a.cpp</longcat_arg_value>\n"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "ssh_read_file" {
		t.Fatalf("unclosed complete = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"/tmp/a.cpp"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LongcatUnclosedIsMalformed(t *testing.T) {
	content := "<longcat_tool_call>ssh_read_file\n<longcat_arg_key>path</longcat_arg_key>\n<longcat_arg_value>/tmp/a"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if len(calls) != 0 || !malformed {
		t.Fatalf("unclosed incomplete = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestHoldContentToolCallStream_UnicodeBeforeMarker(t *testing.T) {
	// U+0130 lowercases to two runes, so a lowered copy would shift the cut.
	const lead = "İ"
	s := lead + "<longcat_tool_call>"
	visible, hold, suppress := HoldContentToolCallStream(s, false)
	if !suppress || hold != "" || visible != lead {
		t.Fatalf("visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
}

func TestParseContentToolCallsDetailed_LongcatWordIsNotACall(t *testing.T) {
	content := "LongCat writes longcat_tool_call in its prompt, then answers."
	calls, malformed := ParseContentToolCallsDetailed(content)
	if len(calls) != 0 || malformed {
		t.Fatalf("prose = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_QwenFunctionEq(t *testing.T) {
	content := `<function=bash>
<parameter=command>python gen_poster_v4.py</parameter>
</function>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"python gen_poster_v4.py"}` {
		t.Fatalf("arguments = %q", got)
	}
}

func TestParseContentToolCallsDetailed_ToolCallNamedInvoke(t *testing.T) {
	content := `<tool_call name="write_file"><invoke name="write_file"><parameter name="path">poster.py</parameter><parameter name="content">print(1)</parameter></invoke></tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("named invoke = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "write_file" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"poster.py"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_FunctionEqInsideToolCallIsNotDuplicated(t *testing.T) {
	content := `<tool_call>{"name":"write_file","arguments":{"path":"notes.md","content":"<function=bash>\n<parameter=command>dir</parameter>\n</function>"}}</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("nested function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "write_file" {
		t.Fatalf("tool name = %q, want write_file only", calls[0].Function.Name)
	}
}

func TestParseContentToolCallsDetailed_FunctionEqInsideGLMArgsIsNotStolen(t *testing.T) {
	content := `<tool_call>write_file
<arg_key>path</arg_key>
<arg_value>notes.md</arg_value>
<arg_key>content</arg_key>
<arg_value>
<function=bash>
<parameter=command>dir</parameter>
</function>
</arg_value>
</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("GLM nested function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "write_file" {
		t.Fatalf("tool name = %q, want write_file not inner bash", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"notes.md"`) {
		t.Fatalf("path missing: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_MultipleFunctionEqInsideToolCall(t *testing.T) {
	content := `<tool_call>
<function=write_file>
<parameter=path>gen_poster.py</parameter>
<parameter=content>print(1)</parameter>
</function>
<function=bash>
<parameter=command>python gen_poster.py</parameter>
</function>
</tool_call>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 2 {
		t.Fatalf("paired function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "write_file" || calls[1].Function.Name != "bash" {
		t.Fatalf("tool names = %q %q", calls[0].Function.Name, calls[1].Function.Name)
	}
}

func TestParseContentToolCallsDetailed_Qwen4VLLMHermesText(t *testing.T) {
	// vLLM 0.34 Qwen4 without a tool-call parser writes this dialect into
	// content. The spaces around the tags and the parameter value on its
	// own line are the bytes the server returned.
	content := " <tool_call> \n<function=get_weather>\n<parameter=city>\nBeijing\n</parameter>\n</function>\n </tool_call>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("qwen4 text protocol = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "get_weather" {
		t.Fatalf("name = %q", calls[0].Function.Name)
	}
	if calls[0].Function.Arguments != `{"city":"Beijing"}` {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
	msg := &Message{Content: content}
	reason, changed := adoptLeakedToolCalls(msg, content)
	if !changed || reason != "tool_calls" || msg.Content != "" || len(msg.ToolCalls) != 1 {
		t.Fatalf("adopt = reason %q changed %v content %q calls %#v", reason, changed, msg.Content, msg.ToolCalls)
	}
	if msg.ToolCalls[0].Function.Name != "get_weather" || msg.ToolCalls[0].Function.Arguments != `{"city":"Beijing"}` {
		t.Fatalf("adopted call = %#v", msg.ToolCalls[0].Function)
	}
}

func TestParseContentToolCallsDetailed_CodexWrappedXMLFunctionEqIsNotDuplicated(t *testing.T) {
	content := `<turn: tool_call>
<tool_call>
<function=bash>
<parameter=command>python gen_poster.py</parameter>
</function>
</tool_call>
</turn>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("codex+xml function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want one bash call", calls[0].Function.Name)
	}
}

func TestParseContentToolCallsDetailed_UnclosedToolCallFunctionEqIsNotDuplicated(t *testing.T) {
	content := `<tool_call>
<function=bash>
<parameter=command>python gen_poster_v4.py</parameter>
</function>`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("unclosed tool_call + function= = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want one bash call", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"python gen_poster_v4.py"}` {
		t.Fatalf("arguments = %q", got)
	}
}

func TestParseContentToolCallsDetailed_UnclosedNameOnlyIsMalformed(t *testing.T) {
	calls, malformed := ParseContentToolCallsDetailed(`<tool_call>write_file`)
	if !malformed || len(calls) != 0 {
		t.Fatalf("name-only unclosed tool call = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_PlainToolCallToolParametersAliases(t *testing.T) {
	content := `TOOL_CALL {"tool":"bash","parameters":{"command":"dir"}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected tool/parameters aliases to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_PlainToolCallNameInputAliases(t *testing.T) {
	content := `TOOL_CALL {"name":"bash","input":{"command":"dir"}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected name/input aliases to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_BareJSONOpenAIToolCalls(t *testing.T) {
	content := `{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"dir\"}"}}]}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected bare OpenAI tool_calls JSON to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].ID != "call_1" {
		t.Fatalf("tool call id = %q, want call_1", calls[0].ID)
	}
	if calls[0].Type != "function" {
		t.Fatalf("tool call type = %q, want function", calls[0].Type)
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_BareJSONFunctionObject(t *testing.T) {
	content := `{"function":{"name":"bash","arguments":{"command":"dir"}}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected bare function object to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_BareJSONLegacyFunctionCall(t *testing.T) {
	content := `{"function_call":{"name":"bash","arguments":"{\"command\":\"dir\"}"}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected bare legacy function_call JSON to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
	if got := calls[0].Function.Arguments; got != `{"command":"dir"}` {
		t.Fatalf("arguments = %q, want JSON object", got)
	}
}

func TestParseContentToolCallsDetailed_BareJSONCallIDAlias(t *testing.T) {
	content := `{"call_id":"call_alias","function":{"name":"bash","arguments":{"command":"dir"}}}`
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected bare function object with call_id to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].ID != "call_alias" {
		t.Fatalf("tool call id = %q, want call_alias", calls[0].ID)
	}
}

func TestParseContentToolCallsDetailed_FencedBareJSONToolCall(t *testing.T) {
	content := "```json\n{\"name\":\"bash\",\"arguments\":{\"command\":\"dir\"}}\n```"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("expected fenced bare JSON tool call to parse cleanly")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", calls[0].Function.Name)
	}
}

func TestParseContentToolCallsDetailed_CompactJSONWithDanglingHy3Args(t *testing.T) {
	content := "web_search {\"query\":\"北京 天气 今天 实时\"}\n" +
		"web_fetch {\"url\":\"https://wttr.in/Beijing?format=j1\"}</arg_value:6124c78e><arg_key:6124c78e>timeout</arg_key:6124c78e><arg_value:6124c78e>30</arg_value:6124c78e>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatalf("complete compact calls with recognizable dangling Hy3 noise should recover: %#v", calls)
	}
	if len(calls) != 2 {
		t.Fatalf("expected both compact calls, got %#v", calls)
	}
	if calls[0].Function.Name != "web_search" || !strings.Contains(calls[0].Function.Arguments, `"query":"北京 天气 今天 实时"`) {
		t.Fatalf("web_search = %#v", calls[0])
	}
	if calls[1].Function.Name != "web_fetch" || !strings.Contains(calls[1].Function.Arguments, `"url":"https://wttr.in/Beijing?format=j1"`) {
		t.Fatalf("web_fetch = %#v", calls[1])
	}
	if !strings.Contains(calls[1].Function.Arguments, `"timeout":30`) {
		t.Fatalf("dangling Hy3 timeout was not merged: %q", calls[1].Function.Arguments)
	}

	closeOnly := "web_fetch {\"url\":\"https://wttr.in/Beijing?format=j1\"}</arg_value:6124c78e>"
	calls, malformed = ParseContentToolCallsDetailed(closeOnly)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_fetch" {
		t.Fatalf("close-only dangling Hy3 = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"url":"https://wttr.in/Beijing?format=j1"`) {
		t.Fatalf("close-only arguments = %q", calls[0].Function.Arguments)
	}

	msg := &Message{Content: content}
	finish, changed := adoptLeakedToolCalls(msg, msg.Content)
	if !changed || finish != "tool_calls" || len(msg.ToolCalls) != 2 || msg.Content != "" {
		t.Fatalf("adopted hybrid finish=%q changed=%v content=%q calls=%#v", finish, changed, msg.Content, msg.ToolCalls)
	}
}

func TestParseContentToolCallsDetailed_ParenCompactHy3Args(t *testing.T) {
	// hy4-flash-free wrote the object in parentheses and left the timeout
	// tags on the next line. The call has to run; the tags must not be the answer.
	content := "Neither memory nor knowledge base has Beijing weather data, so I'll use the network now. Let me fetch real-time weather data.\n" +
		"web_fetch (\"url\":\"https://wttr.in/Beijing?format=j1\")</arg_value:6124c78e>\n" +
		"<arg_key:6124c78e>timeout</arg_key:6124c78e><arg_value:6124c78e>30</arg_value:6124c78e>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_fetch" {
		t.Fatalf("paren compact call = %#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"url":"https://wttr.in/Beijing?format=j1"`) {
		t.Fatalf("url missing: %q", calls[0].Function.Arguments)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"timeout":30`) {
		t.Fatalf("next-line Hy3 timeout was not merged: %q", calls[0].Function.Arguments)
	}

	msg := &Message{Content: content}
	finish, changed := adoptLeakedToolCalls(msg, msg.Content)
	if !changed || finish != "tool_calls" || len(msg.ToolCalls) != 1 || msg.Content != "" {
		t.Fatalf("adopted paren call finish=%q changed=%v content=%q calls=%#v", finish, changed, msg.Content, msg.ToolCalls)
	}

	prose := "Use web_fetch (see the docs) when you need a page."
	calls, malformed = ParseContentToolCallsDetailed(prose)
	if malformed || len(calls) != 0 {
		t.Fatalf("parenthetical prose = %#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_ParenCompactProseNotMalformed(t *testing.T) {
	for _, prose := range []string{
		`web_fetch ("the network tool")`,
		`web_fetch ("hello")`,
		`web_fetch ("url":"https://example.com") thanks`,
		`web_fetch (`,
		`web_fetch ()`,
		`web_fetch (see the docs)`,
		`web_fetch ({see the docs)`,
		`web_fetch ("hello" world)`,
		`web_fetch ("note": not json)`,
		`web_fetch ({"hello" world`,
		`web_fetch ({"hello")`,
		`web_fetch ({"see the docs"`,
		`web_fetch ({"hello"})`,
		`web_fetch ("note": not json`,
		`web_fetch ({"see": the docs`,
		`web_fetch ({}see the docs`,
		`web_fetch ({"url":"x"} extra`,
		`web_fetch ("n":01`,
		`web_fetch ("ok":true story`,
		`web_fetch ({"note":{see the docs`,
		`web_fetch ("note":{see the docs`,
		`web_fetch ({"note":[see`,
	} {
		calls, malformed := ParseContentToolCallsDetailed(prose)
		if malformed || len(calls) != 0 {
			t.Fatalf("prose %q = %#v malformed=%v", prose, calls, malformed)
		}
		msg := &Message{Content: prose}
		finish, changed := adoptLeakedToolCalls(msg, msg.Content)
		if changed || finish != "" || msg.Content != prose {
			t.Fatalf("adopt replaced prose %q finish=%q changed=%v content=%q", prose, finish, changed, msg.Content)
		}
	}

	nospace := `web_fetch("url":"https://example.com")`
	calls, malformed := ParseContentToolCallsDetailed(nospace)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_fetch" || !strings.Contains(calls[0].Function.Arguments, `"url":"https://example.com"`) {
		t.Fatalf("no-space paren call = %#v malformed=%v", calls, malformed)
	}
	inner := `web_fetch ({"url":"https://example.com","timeout":30})`
	calls, malformed = ParseContentToolCallsDetailed(inner)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, `"timeout":30`) {
		t.Fatalf("inner object = %#v malformed=%v", calls, malformed)
	}
	emptyObj := `web_fetch ({})`
	calls, malformed = ParseContentToolCallsDetailed(emptyObj)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_fetch" {
		t.Fatalf("empty object = %#v malformed=%v", calls, malformed)
	}

	mixed := "web_search {\"query\":\"北京\"}\nweb_fetch (\"not a call\")"
	calls, malformed = ParseContentToolCallsDetailed(mixed)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("mixed prose paren = %#v malformed=%v", calls, malformed)
	}

	cutoff := `web_fetch ("url":"https://example.com"`
	calls, malformed = ParseContentToolCallsDetailed(cutoff)
	if !malformed || len(calls) != 0 {
		t.Fatalf("cut-off paren call = %#v malformed=%v", calls, malformed)
	}
	braceCut := `web_fetch ({"url":"https://example.com"`
	calls, malformed = ParseContentToolCallsDetailed(braceCut)
	if !malformed || len(calls) != 0 {
		t.Fatalf("cut-off inner object = %#v malformed=%v", calls, malformed)
	}
	emptyOpen := `web_fetch ({}`
	calls, malformed = ParseContentToolCallsDetailed(emptyOpen)
	if !malformed || len(calls) != 0 {
		t.Fatalf("unclosed empty object = %#v malformed=%v", calls, malformed)
	}
	closedObj := `web_fetch ({"url":"https://example.com"}`
	calls, malformed = ParseContentToolCallsDetailed(closedObj)
	if !malformed || len(calls) != 0 {
		t.Fatalf("object waiting for paren = %#v malformed=%v", calls, malformed)
	}
	nested := `web_fetch ({"opts":{"a":1}})`
	calls, malformed = ParseContentToolCallsDetailed(nested)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, `"opts"`) {
		t.Fatalf("nested object = %#v malformed=%v", calls, malformed)
	}
	nestedOpen := `web_fetch ({"opts":{"a":1}`
	calls, malformed = ParseContentToolCallsDetailed(nestedOpen)
	if !malformed || len(calls) != 0 {
		t.Fatalf("unclosed nested object = %#v malformed=%v", calls, malformed)
	}

	blank := "web_fetch (\"url\":\"https://example.com\")\n\n<arg_key:6124c78e>timeout</arg_key:6124c78e><arg_value:6124c78e>30</arg_value:6124c78e>"
	calls, malformed = ParseContentToolCallsDetailed(blank)
	if malformed || len(calls) != 1 || strings.Contains(calls[0].Function.Arguments, "timeout") {
		t.Fatalf("blank line joined Hy3 args = %#v malformed=%v", calls, malformed)
	}

	openTail := `web_fetch ("url":"https://example.com")</arg`
	calls, malformed = ParseContentToolCallsDetailed(openTail)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_fetch" || !strings.Contains(calls[0].Function.Arguments, `"url":"https://example.com"`) {
		t.Fatalf("unfinished arg tag = %#v malformed=%v", calls, malformed)
	}
	openCloser := `web_fetch ("url":"https://example.com")</arg_value:6124c78e`
	calls, malformed = ParseContentToolCallsDetailed(openCloser)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, "example.com") {
		t.Fatalf("unfinished closer = %#v malformed=%v", calls, malformed)
	}
	closedPair := `web_fetch ("url":"https://example.com")<arg_key:ab>timeout</arg_key:ab><arg_value:ab>30</arg_value:ab><arg`
	calls, malformed = ParseContentToolCallsDetailed(closedPair)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, `"timeout":30`) || !strings.Contains(calls[0].Function.Arguments, "example.com") {
		t.Fatalf("closed pair before unfinished tag = %#v malformed=%v", calls, malformed)
	}
	angleValue := `web_fetch ("url":"https://example.com")<arg_key:ab>see <b>x</arg_key:ab><arg_value:ab>1</arg_value:ab>`
	calls, malformed = ParseContentToolCallsDetailed(angleValue)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, "example.com") || !strings.Contains(calls[0].Function.Arguments, `see \u003cb\u003ex`) {
		t.Fatalf("angle inside value = %#v malformed=%v", calls, malformed)
	}
	openValue := `web_fetch ("url":"https://example.com")<arg_key:ab>see <b`
	calls, malformed = ParseContentToolCallsDetailed(openValue)
	if malformed || len(calls) != 1 || !strings.Contains(calls[0].Function.Arguments, "example.com") || strings.Contains(calls[0].Function.Arguments, "see") {
		t.Fatalf("unfinished value was kept or dropped the call = %#v malformed=%v", calls, malformed)
	}
}

func TestHoldContentToolCallStream_ParenCompactHy3(t *testing.T) {
	prefix := "我先查询实时天气。\n"
	partial := prefix + "web_fetch (\"url\":\"https://wt"
	visible, hold, suppress := HoldContentToolCallStream(partial, false)
	if strings.Contains(visible, "web_fetch") || strings.Contains(visible, "https://") || suppress || visible != prefix || !strings.Contains(hold, "https://wt") {
		t.Fatalf("partial paren call leaked: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream(partial, true)
	if strings.Contains(visible, "web_fetch") || strings.Contains(visible, "https://") || hold != "" || !suppress || visible != prefix {
		t.Fatalf("partial paren call was shown on flush: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	full := prefix + "web_fetch (\"url\":\"https://wttr.in/Beijing?format=j1\")</arg_value:6124c78e>\n" +
		"<arg_key:6124c78e>timeout</arg_key:6124c78e><arg_value:6124c78e>30</arg_value:6124c78e>"
	visible, _, suppress = HoldContentToolCallStream(full, true)
	if !suppress || visible != prefix || strings.Contains(visible, "arg_key") || strings.Contains(visible, "6124c78e") {
		t.Fatalf("complete paren call was not suppressed: visible=%q suppress=%v", visible, suppress)
	}
	prose := "Use web_fetch (see the docs) when you need a page."
	if got, hold, suppress := HoldContentToolCallStream(prose, true); got != prose || hold != "" || suppress {
		t.Fatalf("parenthetical prose was held: visible=%q hold=%q suppress=%v", got, hold, suppress)
	}
}

func TestHoldContentToolCallStream_ParenCompactPending(t *testing.T) {
	visible, hold, suppress := HoldContentToolCallStream("先查。\nweb_fetch (", false)
	if suppress || strings.Contains(visible, "web_fetch") || !strings.HasSuffix(hold, "web_fetch (") {
		t.Fatalf("open paren was not held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	flushed, hold, suppress := HoldContentToolCallStream("先查。\nweb_fetch (", true)
	if suppress || hold != "" || flushed != "先查。\nweb_fetch (" {
		t.Fatalf("open paren flush = visible=%q hold=%q suppress=%v", flushed, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch (see", false)
	if suppress || hold != "" || !strings.Contains(visible, "web_fetch (see") {
		t.Fatalf("letter paren was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	quoted := `先查。\nweb_fetch ("hello")`
	visible, hold, suppress = HoldContentToolCallStream(quoted, true)
	if suppress || hold != "" || visible != quoted {
		t.Fatalf("quoted paren suppressed: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch (\"url\"", false)
	if suppress || strings.Contains(visible, "url") || !strings.Contains(hold, "web_fetch") {
		t.Fatalf("unfinished key was not held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch (\"url\":", false)
	if suppress || strings.Contains(visible, "url") || !strings.Contains(hold, "url") {
		t.Fatalf("key colon was not held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch (\"url\":", true)
	if !suppress || hold != "" || visible != "先查。\n" {
		t.Fatalf("key colon flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	proseColon := "先查。\nweb_fetch (\"note\": not json)"
	visible, hold, suppress = HoldContentToolCallStream(proseColon, true)
	if suppress || hold != "" || visible != proseColon {
		t.Fatalf("closed non-JSON paren was dropped: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	seeBrace := "先查。\nweb_fetch ({see the docs)"
	visible, hold, suppress = HoldContentToolCallStream(seeBrace, false)
	if suppress || hold != "" || visible != seeBrace {
		t.Fatalf("brace prose was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	openKey := "先查。\nweb_fetch ({\"see"
	visible, hold, suppress = HoldContentToolCallStream(openKey, false)
	if suppress || strings.Contains(visible, "see") || !strings.Contains(hold, "see") {
		t.Fatalf("unclosed brace key was not held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream(openKey, true)
	if suppress || hold != "" || visible != openKey {
		t.Fatalf("unclosed brace key flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	braceQuote := "先查。\nweb_fetch ({\"hello\" world"
	visible, hold, suppress = HoldContentToolCallStream(braceQuote, false)
	if suppress || hold != "" || visible != braceQuote {
		t.Fatalf("brace quote prose was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch ({\"url\":\"https://wt", true)
	if !suppress || hold != "" || visible != "先查。\n" || strings.Contains(visible, "https://") {
		t.Fatalf("brace key colon flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	noteOpen := "先查。\nweb_fetch (\"note\": not"
	visible, hold, suppress = HoldContentToolCallStream(noteOpen, false)
	if suppress || strings.Contains(hold, "note") || strings.Contains(hold, "web_fetch") || !strings.Contains(visible, "note") {
		t.Fatalf("non-value after colon was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream(noteOpen, true)
	if suppress || hold != "" || visible != noteOpen {
		t.Fatalf("non-value after colon flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	seeColon := "先查。\nweb_fetch ({\"see\": the docs"
	visible, hold, suppress = HoldContentToolCallStream(seeColon, false)
	if suppress || hold != "" || visible != seeColon {
		t.Fatalf("brace non-value was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	nestedProse := "先查。\nweb_fetch ({\"note\":{see the docs\n下一句。"
	visible, hold, suppress = HoldContentToolCallStream(nestedProse, false)
	if suppress || hold != "" || !strings.Contains(visible, "see") || !strings.Contains(visible, "下一句") {
		t.Fatalf("nested non-object was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch ({\"a\":{", true)
	if !suppress || hold != "" || visible != "先查。\n" {
		t.Fatalf("open nested object flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	emptyJunk := "先查。\nweb_fetch ({}see"
	visible, hold, suppress = HoldContentToolCallStream(emptyJunk, false)
	if suppress || hold != "" || visible != emptyJunk {
		t.Fatalf("junk after empty object was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch (\"n\":30", true)
	if !suppress || hold != "" || visible != "先查。\n" || strings.Contains(visible, "30") {
		t.Fatalf("number value flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch ({}", true)
	if !suppress || hold != "" || visible != "先查。\n" {
		t.Fatalf("empty object flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, _, suppress = HoldContentToolCallStream("先查。\nweb_fetch ({\"url\":\"https://wt\n下一句。", false)
	if !suppress || strings.Contains(visible, "wt") || strings.Contains(visible, "下一句") || visible != "先查。\n" {
		t.Fatalf("finished brace cut-off line stayed visible: visible=%q suppress=%v", visible, suppress)
	}
	visible, _, suppress = HoldContentToolCallStream("先查。\nweb_fetch (\"url\":\"https://wt\n下一句。", false)
	if !suppress || strings.Contains(visible, "wt") || strings.Contains(visible, "下一句") || visible != "先查。\n" {
		t.Fatalf("finished cut-off line stayed visible: visible=%q suppress=%v", visible, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream("先查。\nweb_fetch", false)
	if suppress || strings.Contains(visible, "web_fetch") || !strings.HasSuffix(hold, "web_fetch") {
		t.Fatalf("bare name was not held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}

	openTag := "先查。\nweb_fetch (\"url\":\"https://example.com\")</arg"
	visible, hold, suppress = HoldContentToolCallStream(openTag, false)
	if suppress || strings.Contains(visible, "example.com") || strings.Contains(visible, "web_fetch") || !strings.Contains(hold, "example.com") {
		t.Fatalf("open hy3 tail leaked: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldContentToolCallStream(openTag, true)
	if !suppress || hold != "" || visible != "先查。\n" || strings.Contains(visible, "example.com") {
		t.Fatalf("open hy3 flush = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, _, suppress = HoldContentToolCallStream(openTag+"\n下一句。", false)
	if !suppress || visible != "先查。\n" || strings.Contains(visible, "example.com") || strings.Contains(visible, "下一句") {
		t.Fatalf("finished open hy3 line stayed visible: visible=%q suppress=%v", visible, suppress)
	}
	valued := "先查。\nweb_fetch (\"url\":\"https://example.com\")<arg_key:ab>see <b"
	visible, hold, suppress = HoldContentToolCallStream(valued, false)
	if suppress || strings.Contains(visible, "example.com") || strings.Contains(visible, "see") || !strings.Contains(hold, "see <b") {
		t.Fatalf("angle inside value leaked: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	diverged := "先查。\nweb_fetch (\"url\":\"https://example.com\")</x thanks"
	visible, hold, suppress = HoldContentToolCallStream(diverged, false)
	if suppress || hold != "" || visible != diverged {
		t.Fatalf("diverged tail was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	notTag := "先查。\nweb_fetch (\"url\":\"https://example.com\")<3"
	visible, hold, suppress = HoldContentToolCallStream(notTag, false)
	if suppress || hold != "" || visible != notTag {
		t.Fatalf("non-tag angle was held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
}

func TestContentToolCallDeltaFilter_ParenCompactNameSplit(t *testing.T) {
	var out strings.Builder
	filter := newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch")
	if strings.Contains(out.String(), "web_fetch") {
		t.Fatalf("open tool name streamed: %q", out.String())
	}
	filter.Write(" (see the docs) when you need a page.")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch (see the docs) when you need a page." {
		t.Fatalf("paren prose = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch")
	filter.Write(" (\"url\":\"https://wttr.in/Beijing?format=j1\")")
	filter.Flush()
	if got := out.String(); got != "先查天气。\n" {
		t.Fatalf("split paren call streamed: %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilterWithCompactNames(func(delta string) { out.WriteString(delta) }, openCodeFreeCompactToolName)
	filter.Write("先查天气。\nwebfetch")
	if strings.Contains(out.String(), "webfetch") {
		t.Fatalf("official name streamed early: %q", out.String())
	}
	filter.Write(" (\"url\":\"https://wttr.in/Beijing?format=j1\")")
	filter.Flush()
	if got := out.String(); got != "先查天气。\n" {
		t.Fatalf("split official call streamed: %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilterWithCompactNames(func(delta string) { out.WriteString(delta) }, openCodeFreeCompactToolName)
	filter.Write("先查天气。\nwebfetch")
	filter.Write(" (see the docs).")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nwebfetch (see the docs)." {
		t.Fatalf("official paren prose = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch (\"note\":")
	if strings.Contains(out.String(), "note") || strings.Contains(out.String(), "web_fetch") {
		t.Fatalf("unfinished colon streamed: %q", out.String())
	}
	filter.Write(" not json)")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch (\"note\": not json)" {
		t.Fatalf("closed non-JSON paren = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch ({\"see")
	if strings.Contains(out.String(), "see") {
		t.Fatalf("unfinished brace streamed: %q", out.String())
	}
	filter.Write(" the docs\"})")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch ({\"see the docs\"})" {
		t.Fatalf("closed brace prose = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch ({\"hello\"")
	if strings.Contains(out.String(), "hello") || strings.Contains(out.String(), "web_fetch") {
		t.Fatalf("unresolved brace key streamed: %q", out.String())
	}
	filter.Write(" world")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch ({\"hello\" world" {
		t.Fatalf("brace quote prose = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch (\"note\":")
	filter.Write(" not\n还要说。")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch (\"note\": not\n还要说。" {
		t.Fatalf("non-value colon continued = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch ({\"opts\":{\"a\":")
	if strings.Contains(out.String(), "opts") || strings.Contains(out.String(), "web_fetch") {
		t.Fatalf("nested object streamed: %q", out.String())
	}
	filter.Write("1}})")
	filter.Flush()
	if got := out.String(); got != "先查天气。\n" {
		t.Fatalf("nested object call streamed: %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch (\"url\":\"https://wttr.in/Beijing?format=j1\")</arg_value:ab")
	if strings.Contains(out.String(), "wttr") || strings.Contains(out.String(), "web_fetch") {
		t.Fatalf("unfinished closer streamed: %q", out.String())
	}
	filter.Write(">")
	filter.Flush()
	if got := out.String(); got != "先查天气。\n" || strings.Contains(got, "wttr") {
		t.Fatalf("completed closer streamed: %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch (\"url\":\"https://example.com\")</")
	if strings.Contains(out.String(), "example.com") {
		t.Fatalf("open closer streamed: %q", out.String())
	}
	filter.Write("x thanks")
	filter.Flush()
	if got := out.String(); got != "先查天气。\nweb_fetch (\"url\":\"https://example.com\")</x thanks" {
		t.Fatalf("diverged closer = %q", got)
	}

	out.Reset()
	filter = newContentToolCallDeltaFilter(func(delta string) { out.WriteString(delta) })
	filter.Write("先查天气。\nweb_fetch (\"url\":\"https://example.com\")<arg_key:ab>see <b")
	if strings.Contains(out.String(), "example.com") || strings.Contains(out.String(), "see") {
		t.Fatalf("value angle streamed: %q", out.String())
	}
	filter.Write(">x</arg_key:ab><arg_value:ab>1</arg_value:ab>")
	filter.Flush()
	if got := out.String(); got != "先查天气。\n" || strings.Contains(got, "example.com") {
		t.Fatalf("closed value angle streamed: %q", got)
	}
}

func TestHoldContentToolCallStream_CompactJSONCallDoesNotLeak(t *testing.T) {
	prefix := "我先查询实时天气。\n"
	visible, hold, suppress := HoldContentToolCallStream(prefix+"web_search {\"query\":\"北京", false)
	if strings.Contains(visible, "web_search") || strings.Contains(visible, "query") {
		t.Fatalf("partial compact call leaked: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	if !suppress || visible != prefix || hold != "" {
		t.Fatalf("partial compact call was not suppressed at the marker: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, _, suppress = HoldContentToolCallStream(prefix+"web_search {\"query\":\"北京天气\"}\nweb_fetch {\"url\":\"https://wttr.in/Beijing?format=j1\"}</arg_value:6124c78e>", true)
	if !suppress || visible != prefix {
		t.Fatalf("complete compact calls were not suppressed: visible=%q suppress=%v", visible, suppress)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedLeakedGlob(t *testing.T) {
	content := "截图里高亮的是「几何图像」中 `R^n` 没进公式渲染。正在定位第16页源文件并修复。\n terc3 glob_file_search_tool\npath\nC:\\Users\\ma139\\.maclaw\\workspace\\ai-math-handbook\nglob_pattern\n**/*.{html,md,json}<|eos|>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed {
		t.Fatal("expected leaked line-oriented glob call to parse")
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %#v", calls)
	}
	if calls[0].Function.Name != "glob_file_search_tool" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"C:\\Users\\ma139\\.maclaw\\workspace\\ai-math-handbook"`) {
		t.Fatalf("path missing: %q", calls[0].Function.Arguments)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"glob_pattern":"**/*.{html,md,json}"`) {
		t.Fatalf("glob_pattern missing: %q", calls[0].Function.Arguments)
	}
	if strings.Contains(calls[0].Function.Arguments, "<|eos|>") {
		t.Fatalf("special token leaked into args: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedColonArgs(t *testing.T) {
	content := "search_files\npath: src\npattern: **/*.go"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "search_files" {
		t.Fatalf("colon args = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"pattern":"**/*.go"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedWebSearch(t *testing.T) {
	content := "请稍等，我先查询实时信息。\nweb_search\nquery\n北京今天的天气\nmax_results\n5<|eos|>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("web search line call = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"query":"北京今天的天气"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedLastCallWins(t *testing.T) {
	content := "read_file\npath\nC:\\tmp\\old.md\nglob_file_search_tool\npath\nC:\\tmp\\book\nglob_pattern\n**/*.md"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "glob_file_search_tool" {
		t.Fatalf("last call = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"C:\\tmp\\book"`) {
		t.Fatalf("wanted trailing glob path, got %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedBlankValueLine(t *testing.T) {
	content := "glob_file_search_tool\npath\n\nC:\\tmp\\book\nglob_pattern\n**/*.md"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("blank value line = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"path":"C:\\tmp\\book"`) {
		t.Fatalf("path missing after blank line: %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedTrailingProseStillParses(t *testing.T) {
	content := "glob_file_search_tool\npath\nC:\\tmp\\book\nglob_pattern\n**/*.md\n接下来会读取源文件。"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "glob_file_search_tool" {
		t.Fatalf("trailing prose = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"glob_pattern":"**/*.md"`) {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_UseReadFileIsNotAToolCall(t *testing.T) {
	content := "Use read_file\npath\nto the workspace"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 0 {
		t.Fatalf("english prefix stole a tool call: calls=%#v malformed=%v", calls, malformed)
	}
}

func TestHoldContentToolCallStream_BareGlobLineIsNotSuppressed(t *testing.T) {
	content := "Next I will use\nGlob\nto find markdown files."
	visible, hold, suppress := HoldContentToolCallStream(content, true)
	if suppress || hold != "" || visible != content {
		t.Fatalf("bare Glob line suppressed prose: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
}

func TestParseContentToolCallsDetailed_NameOnlyLeakedToolIsMalformed(t *testing.T) {
	content := "正在定位源文件。\n glob_file_search_tool"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if !malformed || len(calls) != 0 {
		t.Fatalf("name-only leaked tool = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestStripAllExtraRemovesLineOrientedGlobTail(t *testing.T) {
	input := "正在定位第16页源文件并修复。\n terc3 glob_file_search_tool\npath\nC:\\tmp\\book\nglob_pattern\n**/*.md<|eos|>"
	got := StripAllExtra(input)
	if strings.Contains(got, "glob_file_search_tool") || strings.Contains(got, "terc3") || strings.Contains(got, "glob_pattern") {
		t.Fatalf("StripAllExtra leaked line-oriented tool call: %q", got)
	}
	if got != "正在定位第16页源文件并修复。" {
		t.Fatalf("StripAllExtra() = %q", got)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedProseIsNotAToolCall(t *testing.T) {
	content := "Please use glob_file_search_tool if you need to find files by pattern."
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 0 {
		t.Fatalf("prose mention parsed as tool call: calls=%#v malformed=%v", calls, malformed)
	}
}

func TestParseContentToolCallsDetailed_LineOrientedUnparsedEOSIsMalformed(t *testing.T) {
	content := "正在定位源文件。\n glob_file_search_tool\n<path\n<|eos|>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if !malformed || len(calls) != 0 {
		t.Fatalf("unparsed leaked tool markup = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestHoldContentToolCallStream_DoesNotHoldOrdinaryGlobProse(t *testing.T) {
	for _, content := range []string{"Please use glob", "use glob", "That is global"} {
		visible, hold, suppress := HoldContentToolCallStream(content, true)
		if suppress || hold != "" || visible != content {
			t.Fatalf("ordinary prose %q was treated as a leaked tool line: visible=%q hold=%q suppress=%v", content, visible, hold, suppress)
		}
	}
}

func TestHoldContentToolCallStream_HoldsDigitJunkGlobPrefix(t *testing.T) {
	visible, hold, suppress := HoldContentToolCallStream("正在定位。\n terc3 glob", false)
	if suppress || strings.Contains(visible, "terc3") {
		t.Fatalf("digit-junk glob prefix should be held: visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	if !strings.Contains(hold, "terc3 glob") {
		t.Fatalf("expected hold of terc3 glob prefix, hold=%q", hold)
	}
}

func TestHoldContentToolCallStream_HoldsIncompleteLeakedGlobLine(t *testing.T) {
	visible, hold, suppress := HoldContentToolCallStream("正在定位第16页源文件并修复。\n terc3 glob_", false)
	if suppress {
		t.Fatal("incomplete leaked glob line should be held, not suppressed yet")
	}
	if strings.Contains(visible, "terc3") || strings.Contains(visible, "glob_") {
		t.Fatalf("incomplete leaked glob line was visible: %q hold=%q", visible, hold)
	}
	if !strings.Contains(hold, "glob_") {
		t.Fatalf("expected hold of incomplete glob line, hold=%q", hold)
	}
}

func TestFirstContentToolCallMarkerIndex_LineOrientedGlob(t *testing.T) {
	content := "正在定位第16页源文件并修复。\n terc3 glob_file_search_tool\npath\nC:\\tmp"
	idx := FirstContentToolCallMarkerIndex(content)
	if idx < 0 || !strings.Contains(content[idx:], "glob_file_search_tool") {
		t.Fatalf("marker index = %d, want leaked tool line", idx)
	}
	visible, _, suppress := HoldContentToolCallStream(content, true)
	if !suppress {
		t.Fatal("leaked glob tool call must be suppressed from the stream")
	}
	if strings.Contains(visible, "glob_file_search_tool") || strings.Contains(visible, "terc3") {
		t.Fatalf("leaked tool text visible: %q", visible)
	}
	if !strings.Contains(visible, "正在定位第16页源文件并修复。") {
		t.Fatalf("prose before leaked tool was dropped: %q", visible)
	}
}

func TestParseContentToolCallsDetailed_BareJSONDoesNotMisclassifyData(t *testing.T) {
	for _, content := range []string{
		`{"name":"Alice","city":"Beijing"}`,
		`[{"name":"Alice"}]`,
	} {
		calls, malformed := ParseContentToolCallsDetailed(content)
		if malformed {
			t.Fatalf("ordinary JSON should not be malformed: %s", content)
		}
		if len(calls) != 0 {
			t.Fatalf("ordinary JSON parsed as tool call: %#v", calls)
		}
	}
}

func TestParseContentToolCallsDetailed_Hy3SuffixedWebSearch(t *testing.T) {
	content := "直接搜索。\n" +
		"<tool_call:6124c78e>web_search<tool_sep:6124c78e>\n" +
		"<arg_key:6124c78e>query</arg_key:6124c78e>\n" +
		"<arg_value:6124c78e>北京 天气 今天 实时</arg_value:6124c78e>\n" +
		"</tool_call:6124c78e>\n" +
		"</tool_calls:6124c78e>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("hy3 web_search = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "web_search" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if calls[0].Function.Arguments != `{"query":"北京 天气 今天 实时"}` {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_Hy3OpensourceKeepsNumbers(t *testing.T) {
	content := "<tool_calls:opensource>\n" +
		"<tool_call:opensource>ssh_read_file<tool_sep:opensource>\n" +
		"<arg_key:opensource>path</arg_key:opensource>\n" +
		"<arg_value:opensource>/tmp/a</arg_value:opensource>\n" +
		"<arg_key:opensource>offset</arg_key:opensource>\n" +
		"<arg_value:opensource>401</arg_value:opensource>\n" +
		"<arg_key:opensource>limit</arg_key:opensource>\n" +
		"<arg_value:opensource>400</arg_value:opensource>\n" +
		"</tool_call:opensource>\n" +
		"</tool_calls:opensource>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 {
		t.Fatalf("hy3 opensource = calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "ssh_read_file" {
		t.Fatalf("tool name = %q", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"/tmp/a"`) {
		t.Fatalf("path = %q", calls[0].Function.Arguments)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"offset":401`) || !strings.Contains(calls[0].Function.Arguments, `"limit":400`) {
		t.Fatalf("numeric args = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_Hy3UnclosedCompleteStillRuns(t *testing.T) {
	content := "<tool_call:ab12>web_search<tool_sep:ab12>\n" +
		"<arg_key:ab12>query</arg_key:ab12>\n" +
		"<arg_value:ab12>北京天气</arg_value:ab12>\n"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("unclosed hy3 = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "北京天气") {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_Hy3UppercaseSuffix(t *testing.T) {
	content := "<tool_call:OpenSource>web_search<tool_sep:OpenSource>\n" +
		"<arg_key:OpenSource>query</arg_key:OpenSource>\n" +
		"<arg_value:OpenSource>北京天气</arg_value:OpenSource>\n" +
		"</tool_call:OpenSource>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("uppercase suffix = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "北京天气") {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_Hy3AdjacentEmptyOpenStillRuns(t *testing.T) {
	content := "<tool_call:abc><tool_call:abc>web_search<tool_sep:abc>\n" +
		"<arg_key:abc>query</arg_key:abc>\n" +
		"<arg_value:abc>北京天气</arg_value:abc>\n" +
		"</tool_call:abc>"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("adjacent open = calls=%#v malformed=%v", calls, malformed)
	}
	if !strings.Contains(calls[0].Function.Arguments, "北京天气") {
		t.Fatalf("arguments = %q", calls[0].Function.Arguments)
	}
}

func TestParseContentToolCallsDetailed_Hy3MentionIsNotACall(t *testing.T) {
	content := "模板写成 <tool_call:opensource> 这样，后面才是参数。"
	calls, malformed := ParseContentToolCallsDetailed(content)
	if malformed || len(calls) != 0 {
		t.Fatalf("mention = calls=%#v malformed=%v", calls, malformed)
	}
}

func TestAdoptLeakedToolCalls_Hy3InReasoningDropsPrematureAnswer(t *testing.T) {
	msg := &Message{
		Content: "根据搜索到的公开预报信息：北京 26°C",
		ReasoningContent: "直接搜索。\n" +
			"<tool_call:6124c78e>web_search<tool_sep:6124c78e>\n" +
			"<arg_key:6124c78e>query</arg_key:6124c78e>\n" +
			"<arg_value:6124c78e>北京 天气 今天 实时</arg_value:6124c78e>\n" +
			"</tool_call:6124c78e>\n" +
			"</tool_calls:6124c78e>",
	}
	finish, changed := adoptLeakedToolCalls(msg, msg.Content)
	if !changed || finish != "tool_calls" {
		t.Fatalf("finish=%q changed=%v", finish, changed)
	}
	if msg.Content != "" {
		t.Fatalf("premature answer kept: %q", msg.Content)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "web_search" {
		t.Fatalf("tool calls = %#v", msg.ToolCalls)
	}
	if msg.ReasoningContent != "直接搜索。" {
		t.Fatalf("reasoning = %q", msg.ReasoningContent)
	}
}

func TestHoldHy3ToolMarkupKeepsProse(t *testing.T) {
	visible, hold, suppress := HoldHy3ToolMarkup("直接搜索。\n<tool_cal", false)
	if suppress || hold != "<tool_cal" || visible != "直接搜索。\n" {
		t.Fatalf("partial = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldHy3ToolMarkup("直接搜索。\n<tool_call:6124c78e>web_search", false)
	if !suppress || hold != "" || visible != "直接搜索。\n" {
		t.Fatalf("open = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = HoldHy3ToolMarkup("直接搜索。\n<tool_cal", true)
	if suppress || hold != "" || visible != "直接搜索。\n" {
		t.Fatalf("flush partial = visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsLineOrientedGlob(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"正在定位第16页源文件并修复。\n terc3 glob_file_search_tool\npath\nC:\\tmp\\book\nglob_pattern\n**/*.md<|eos|>"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected converted tool call, got %#v", resp.Choices)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.ToolCalls[0].Function.Name; got != "glob_file_search_tool" {
		t.Fatalf("tool name = %q", got)
	}
	if strings.TrimSpace(resp.Choices[0].Message.Content) != "" {
		t.Fatalf("leaked tool text remained in content: %q", resp.Choices[0].Message.Content)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsPlainToolCall(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"TOOL_CALL\n{\"function\":\"ssh_execute_command\",\"args\":{\"host\":\"example.com\",\"username\":\"root\",\"command\":\"df -h\"}}"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsBareJSONToolCalls(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"{\"tool_calls\":[{\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"command\\\":\\\"dir\\\"}\"}}]}"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsBareJSONLegacyFunctionCall(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"{\"function_call\":{\"name\":\"bash\",\"arguments\":\"{\\\"command\\\":\\\"dir\\\"}\"}}"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

func TestOpenAISDKChatStreamSuppressesPlainToolCallTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"开始执行\nTOOL"},"finish_reason":null}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"_CALL\n{\"function\":\"ssh_execute_command\",\"args\":{\"host\":\"example.com\",\"username\":\"root\",\"password\":\"<redacted>\",\"command\":\"df -h\"}}"},"finish_reason":null}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, _, _, err := openAISDKChatStream(context.Background(), corelib.MaclawLLMConfig{
		URL:   srv.URL + "/v1",
		Key:   "test-key",
		Model: "test-model",
	}, []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}],"stream":true}`), srv.Client(), func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if err != nil {
		t.Fatalf("openAISDKChatStream: %v", err)
	}
	if strings.Contains(streamed.String(), "TOOL") || strings.Contains(streamed.String(), "password") {
		t.Fatalf("streamed tool JSON leaked: %q", streamed.String())
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].Message.ToolCalls[0].Function.Name; got != "ssh" {
		t.Fatalf("tool name = %q, want ssh", got)
	}
}

func TestOpenAISDKChatRawPreservesToolSchemaBody(t *testing.T) {
	var captured string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		captured = string(data)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "chatcmpl-test",
			"choices": []map[string]interface{}{{
				"message": map[string]interface{}{"role": "assistant", "content": "ok"},
			}},
		})
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Key: "test-key", Model: "test-model"}
	_, body, err := BuildOpenAIChatRequestData(cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, OpenAIChatRequestOptions{
		Tools: []map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name": "get_weather",
				"parameters": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{"city": map[string]interface{}{"type": "string"}},
					"required":   []interface{}{"city"},
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("BuildOpenAIChatRequestData: %v", err)
	}
	if strings.Contains(string(body), `"properties":{"city":{"type":"string"},"properties":{},"type":"object"}`) {
		t.Fatalf("builder changed tool schema before SDK: %s", string(body))
	}
	if _, _, err := openAISDKChatRaw(context.Background(), cfg, body, srv.Client()); err != nil {
		t.Fatalf("openAISDKChatRaw: %v", err)
	}
	if !strings.Contains(captured, `"parameters":{"properties":{"city":{"type":"string"}},"required":["city"],"type":"object"}`) {
		t.Fatalf("SDK request changed tool schema: %s", captured)
	}
}

func TestOpenAISDKRawBodyTransportDoesNotRestoreRequestReplayForOwnerBoundRequest(t *testing.T) {
	body := []byte(`{"model":"test-model","tools":[]}`)
	base := roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if request.GetBody != nil {
			t.Fatal("raw-body SDK transport restored a replayable request body")
		}
		got, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(body) {
			t.Fatalf("wire body = %s, want %s", got, body)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil
	})
	request, err := http.NewRequest(http.MethodPost, "https://example.test/v1/chat/completions", strings.NewReader(`caller body`))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the normal bytes.Reader setup used by SDK callers. The wrapper
	// must not leave this replay hook in place after replacing the exact body.
	request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("caller body")), nil
	}
	request = request.WithContext(WithTransparentRequestRetriesDisabled(request.Context()))
	response, err := (openAISDKRawBodyTransport{base: base, body: body}).RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
}

func TestOpenAISDKUnusedStreamPathDoesNotFollowOwnerBoundRedirect(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected.Add(1)
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/redirected", http.StatusTemporaryRedirect)
	}))
	defer source.Close()

	ctx := WithTransparentRequestRetriesDisabled(context.Background())
	_, _, _, err := openAISDKChatStreamUnused(ctx, corelib.MaclawLLMConfig{
		URL:   source.URL + "/v1",
		Model: "test-model",
	}, []byte(`{"model":"test-model","stream":true,"tools":[]}`), source.Client(), nil, nil)
	if err == nil {
		t.Fatal("owner-bound redirect unexpectedly completed")
	}
	if got := redirected.Load(); got != 0 {
		t.Fatalf("owner-bound SDK stream followed redirect %d times", got)
	}
}

func TestParseAnthropicResponseBody_ConvertsPlainToolCall(t *testing.T) {
	body := []byte(`{"content":[{"type":"text","text":"TOOL_CALL\n{\"function\":\"ssh_execute_command\",\"args\":{\"host\":\"example.com\",\"username\":\"root\",\"command\":\"df -h\"}}"}],"stop_reason":"end_turn"}`)
	resp, err := parseAnthropicResponseBody(body)
	if err != nil {
		t.Fatalf("parseAnthropicResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

func TestParseAnthropicSSEStream_ConvertsPlainToolCallAndSuppressesTokens(t *testing.T) {
	body := strings.NewReader(
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"checking\nTOOL"}}` + "\n\n" +
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"_CALL\n{\"function\":\"ssh_execute_command\",\"args\":{\"host\":\"example.com\",\"username\":\"root\",\"password\":\"<redacted>\",\"command\":\"df -h\"}}"}}` + "\n\n" +
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}` + "\n\n",
	)
	var streamed strings.Builder
	resp, err := parseAnthropicSSEStream(body, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseAnthropicSSEStream: %v", err)
	}
	if strings.Contains(streamed.String(), "TOOL") || strings.Contains(streamed.String(), "password") {
		t.Fatalf("streamed tool JSON leaked: %q", streamed.String())
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].Message.ToolCalls[0].Function.Name; got != "ssh" {
		t.Fatalf("tool name = %q, want ssh", got)
	}
}

func TestParseAnthropicSSEStream_SuppressesDetailsAndConvertsAngleArrayToolCall(t *testing.T) {
	body := strings.NewReader(
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"visible\n<det"}}` + "\n\n" +
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"ails><summary>思考过程</summary>hidden</details>\n<tool"}}` + "\n\n" +
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"_call[]>\n{\"name\":\"write_file\",\"arguments\":{\"file_path\":\"e:\\\\CRM\\\\docs\\\\technical-design.md\",\"content\":\"hello\"}}"}}` + "\n\n" +
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}` + "\n\n",
	)
	var streamed strings.Builder
	resp, err := parseAnthropicSSEStream(body, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseAnthropicSSEStream: %v", err)
	}
	streamedText := streamed.String()
	if strings.Contains(streamedText, "<details") || strings.Contains(streamedText, "hidden") || strings.Contains(streamedText, "<tool_call") || strings.Contains(streamedText, "write_file") {
		t.Fatalf("streamed hidden/tool content leaked: %q", streamedText)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "" {
		t.Fatalf("content = %q, want empty when content tool call is converted", msg.Content)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := msg.ToolCalls[0].Function.Name; got != "write_file" {
		t.Fatalf("tool name = %q, want write_file", got)
	}
	if !strings.Contains(msg.ToolCalls[0].Function.Arguments, `"file_path"`) {
		t.Fatalf("arguments missing file_path: %q", msg.ToolCalls[0].Function.Arguments)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsDeepSeekDSML(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"查一下\n<｜DSML｜tool_calls>\n<｜DSML｜invoke name=\"web_search\">\n<｜DSML｜parameter name=\"query\" string=\"true\">杭州天气</｜DSML｜parameter>\n</｜DSML｜invoke>\n</｜DSML｜tool_calls>"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.ToolCalls[0].Function.Name; got != "web_search" {
		t.Fatalf("tool name = %q", got)
	}
}

func TestParseNonStreamOpenAIResponseBody_ConvertsContentCodexToolCall(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"<turn: tool_call><invoke name=\"bash\"><parameter name=\"command\" string=\"true\">echo hi</parameter></invoke></turn>"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

func TestParseNonStreamOpenAIResponseBody_MalformedContentToolCall(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"<turn: tool_call><invoke name=\"bash\">"},"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if got := resp.Choices[0].Message.Content; got != MalformedContentToolCallErrorMsg {
		t.Fatalf("content = %q, want malformed message", got)
	}
}

func TestParseSSEStream_ConvertsDeepSeekDSML(t *testing.T) {
	body := strings.NewReader(
		`data: {"choices":[{"delta":{"content":"查一下\n"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{"content":"<｜DSML｜tool_calls><｜DSML｜invoke name=\"web_search\"><｜DSML｜parameter name=\"query\" string=\"true\">杭州天气</｜DSML｜parameter><｜DSML｜parameter name=\"count\" string=\"false\">5</｜DSML｜parameter></｜DSML｜invoke></｜DSML｜tool_calls>"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n",
	)
	var streamed strings.Builder
	resp, err := parseSSEStream(body, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseSSEStream: %v", err)
	}
	if got := streamed.String(); got != "查一下\n" {
		t.Fatalf("streamed DSML markup: %q", got)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
	call := resp.Choices[0].Message.ToolCalls[0]
	if call.Function.Name != "web_search" || call.Function.Arguments != `{"query":"杭州天气"}` {
		t.Fatalf("converted call = %#v", call)
	}
}

func TestParseSSEToResponse_ConvertsContentCodexToolCall(t *testing.T) {
	body := strings.NewReader(
		`data: {"choices":[{"delta":{"content":"<turn: tool_call><invoke name=\"bash\">"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{"content":"<parameter name=\"command\" string=\"true\">echo hi</parameter></invoke></turn>"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n",
	)
	var streamed strings.Builder
	resp, err := parseSSEStream(body, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseSSEStream: %v", err)
	}
	if streamed.String() != "" {
		t.Fatalf("streamed raw tool XML: %q", streamed.String())
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
}

func TestParsePublicSSEToResponse_ConvertsContentCodexToolCall(t *testing.T) {
	body := []byte(
		`data: {"choices":[{"delta":{"content":"<turn: tool_call><invoke name=\"bash\"><parameter name=\"command\" string=\"true\">echo hi</parameter></invoke></turn>"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n",
	)
	resp, err := ParseSSEToResponse(body)
	if err != nil {
		t.Fatalf("ParseSSEToResponse: %v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one converted tool call, got %#v", resp)
	}
	if got := resp.Choices[0].FinishReason; got != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got)
	}
}

// Regression: Mistral's hosted reasoning models stream one final chunk whose
// delta.content is a content-part array (thinking + text). A string-typed
// field failed to unmarshal that chunk, so every reasoning delta and the
// closing text chunk were silently dropped and the visible answer stayed empty.
func TestParseSSEStream_MistralHostedThinkingArrayDeltas(t *testing.T) {
	body := []byte(
		`data: {"id":"m-1","choices":[{"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdef","choices":[{"delta":{"index":0,"content":[{"type":"thinking","thinking":[{"type":"text","text":"T1"}],"closed":true}]},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdefg","choices":[{"delta":{"index":0,"content":[{"type":"thinking","thinking":[{"type":"text","text":"T2"}],"closed":true}]},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdefgh","choices":[{"delta":{"index":0,"content":[{"type":"thinking","thinking":[{"type":"text","text":"."}],"closed":true},{"type":"text","text":"OK"}]},"finish_reason":"stop"}]}` + "\n\n" +
			`data: [DONE]` + "\n\n",
	)
	var streamed, reasoning strings.Builder
	resp, err := parseSSEStreamWithReasoning(bytes.NewReader(body), func(delta string) {
		streamed.WriteString(delta)
	}, func(delta string) {
		reasoning.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	if got := streamed.String(); got != "OK" {
		t.Fatalf("visible stream = %q, want OK", got)
	}
	if got := reasoning.String(); got != "T1T2." {
		t.Fatalf("reasoning stream = %q, want T1T2.", got)
	}
	if got := resp.Choices[0].Message.Content; got != "OK" {
		t.Fatalf("final content = %q, want OK", got)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "T1T2." {
		t.Fatalf("final reasoning = %q, want T1T2.", got)
	}
}

// Mistral Large 4 answers non-stream chat with message.content as a block
// array: thinking parts feed reasoning_content, text parts join the reply,
// unknown block types are ignored, and tool_calls pass through unchanged.
func TestParseNonStreamOpenAIResponseBody_MistralHostedContentArray(t *testing.T) {
	body := []byte(`{"id":"m-1","choices":[{"message":{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":[{"type":"text","text":"T1"},{"type":"text","text":"T2"}]},` +
		`{"type":"text","text":"OK"},` +
		`{"type":"refusal","text":"skip"}]},` +
		`"finish_reason":"stop"}]}`)
	resp, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if msg.Content != "OK" {
		t.Fatalf("content = %q, want OK", msg.Content)
	}
	if msg.ReasoningContent != "T1\nT2" {
		t.Fatalf("reasoning_content = %q, want %q", msg.ReasoningContent, "T1\nT2")
	}
	if _, isArray := msg.RawContent.([]interface{}); !isArray {
		t.Fatalf("raw content = %#v, want the wire array", msg.RawContent)
	}

	withCall := []byte(`{"id":"m-2","choices":[{"message":{"role":"assistant","content":[],` +
		`"tool_calls":[{"id":"c1","type":"function","function":{"name":"ping","arguments":"{}"}}]},` +
		`"finish_reason":"tool_calls"}]}`)
	resp, err = ParseNonStreamOpenAIResponseBody(withCall)
	if err != nil {
		t.Fatalf("ParseNonStreamOpenAIResponseBody tool call: %v", err)
	}
	msg = resp.Choices[0].Message
	if msg.Content != "" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "ping" {
		t.Fatalf("empty array tool call = content %q calls %#v", msg.Content, msg.ToolCalls)
	}
}

func TestParseSSEToResponse_MistralHostedThinkingArrayDeltas(t *testing.T) {
	body := []byte(
		`data: {"id":"m-1","choices":[{"delta":{"content":""},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdef","choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"We"}],"closed":true}]},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdefg","choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":" need answer"}],"closed":true}]},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"m-1","p":"abcdefgh","choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"."}],"closed":true},{"type":"text","text":"OK"}]},"finish_reason":"stop"}]}` + "\n\n" +
			`data: [DONE]` + "\n\n",
	)
	resp, err := ParseSSEToResponse(body)
	if err != nil {
		t.Fatalf("ParseSSEToResponse: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if msg.Content != "OK" {
		t.Fatalf("content = %q, want OK", msg.Content)
	}
	if msg.ReasoningContent != "We need answer." {
		t.Fatalf("reasoning_content = %q, want %q", msg.ReasoningContent, "We need answer.")
	}
}

func TestParseSSEToResponse_DoesNotDropNormalAnglePrefix(t *testing.T) {
	body := strings.NewReader(
		`data: {"choices":[{"delta":{"content":"<t"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{"content":"able>ok"},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n",
	)
	var streamed strings.Builder
	resp, err := parseSSEStream(body, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseSSEStream: %v", err)
	}
	if got := streamed.String(); got != "<table>ok" {
		t.Fatalf("streamed = %q, want normal text", got)
	}
	if got := resp.Choices[0].Message.Content; got != "<table>ok" {
		t.Fatalf("content = %q, want normal text", got)
	}
}

// A single Chat Completions data line is not bounded by MaxToolArgumentsBytes:
// a gateway may resend a whole tool_calls array, and a content or reasoning
// delta can be large too. At the old 256 KiB scan limit such a line aborted the
// entire turn with "bufio.Scanner: token too long", the agent loop saw an empty
// response, and the user was shown "模型连续返回空响应"
// (BR-20261123-9FD249AF31B3). The reader now keeps a 4 MiB line, and a longer
// line is skipped instead of failing the turn.
func TestParseSSEStreamWithReasoningAcceptsLinePastOldScanLimit(t *testing.T) {
	const padLen = 400 * 1024
	chunk, err := json.Marshal(map[string]any{
		"id": "resp-big-line",
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"content": strings.Repeat("c", padLen)},
		}},
	})
	if err != nil {
		t.Fatalf("marshal chunk: %v", err)
	}
	if len(chunk) <= 256*1024 {
		t.Fatalf("fixture line is %d bytes, must exceed the old limit", len(chunk))
	}
	body := "data: " + string(chunk) + "\n\ndata: [DONE]\n\n"

	response, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body)), nil, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	if got := len(response.Choices[0].Message.Content); got < padLen {
		t.Fatalf("content length = %d, want at least %d", got, padLen)
	}
}

// A line past the scan window must not fail the turn. The agent loop drops a
// response paired with a read error, which is how "token too long" became
// "模型连续返回空响应". Later lines are the rest of the turn.
func TestParseSSEStreamWithReasoningKeepsLaterLinesWhenOneExceedsScanLimit(t *testing.T) {
	const maxLine = 64 * 1024
	splitter := newSSELineSplitter(maxLine)
	oversized := append([]byte("data: {"), bytes.Repeat([]byte("x"), maxLine)...)
	body := append(append([]byte(nil), oversized...), []byte("\n\ndata: {\"id\":\"resp-after\",\"choices\":[{\"delta\":{\"content\":\"kept\"},\"finish_reason\":\"stop\"}]}\n\n")...)

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Split(splitter)
	scanner.Buffer(make([]byte, 0, 1024), maxLine+1)
	if !scanner.Scan() || scanner.Text() != sseStreamLineTooLarge {
		t.Fatalf("scanner dropped the oversized line as a hard error: %v", scanner.Err())
	}
	if !scanner.Scan() || !strings.Contains(scanner.Text(), "kept") {
		t.Fatalf("scanner dropped the line after the oversized one: %q err=%v", scanner.Text(), scanner.Err())
	}

	response, err := parseSSEStreamWithReasoning(bytes.NewReader(body), nil, nil)
	if err != nil {
		t.Fatalf("usable prefix must not fail the turn: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	if got := response.Choices[0].Message.Content; got != "kept" {
		t.Fatalf("content = %q, want the line after the skipped one", got)
	}
	if response.Choices[0].FinishReason == "length" {
		t.Fatalf("a closed text turn was marked truncated: %#v", response.Choices[0])
	}
}

func TestParseSSEStreamWithReasoningMarksCutArgumentsWhenLineExceedsScanLimit(t *testing.T) {
	const maxLine = 8 * 1024
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	body := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_cut\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"\"}}]}}]}\n\n" +
		strings.Repeat("x", maxLine+1) + "\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
	response, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	if err != nil {
		t.Fatalf("cut arguments must not fail the turn: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	choice := response.Choices[0]
	// The later provider stop stays. The skipped line cut the arguments, so
	// the call is recovered as truncated instead of executed or failing the turn.
	if len(choice.TruncatedToolNames) == 0 {
		t.Fatalf("cut call was not marked truncated: %#v", choice)
	}
	if len(choice.Message.ToolCalls) != 0 {
		t.Fatalf("incomplete call was kept executable: %#v", choice.Message.ToolCalls)
	}
}

func TestParseSSEToResponseKeepsLaterLinesWhenOneExceedsOldScanLimit(t *testing.T) {
	chunk, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta": map[string]any{"content": strings.Repeat("c", 300*1024)},
		}},
	})
	if err != nil {
		t.Fatalf("marshal chunk: %v", err)
	}
	body := append([]byte("data: "), chunk...)
	body = append(body, []byte("\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"after\"},\"finish_reason\":\"stop\"}]}\n\n")...)
	response, err := ParseSSEToResponse(body)
	if err != nil {
		t.Fatalf("ParseSSEToResponse: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	got := response.Choices[0].Message.Content
	if !strings.Contains(got, "after") {
		t.Fatalf("content = %q, want the line after the oversized one", got)
	}
	if response.Choices[0].FinishReason == "length" {
		t.Fatalf("a closed text turn was marked truncated: %#v", response.Choices[0])
	}
}

// Skipping one physical line must not splice the next data line onto the
// previous event. The following JSON is a new chunk, not a continuation of
// the dropped line, and the comment between them is not payload.
func TestSSELineSplitterDoesNotJoinNextDataOntoSkippedLine(t *testing.T) {
	const maxLine = 32
	body := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"before\"}}]}\n\n" +
		": " + strings.Repeat("x", maxLine) + "\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"after\"}}]}\n\n")
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Split(newSSELineSplitter(maxLine))
	scanner.Buffer(make([]byte, 0, 16), maxLine+1)

	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(lines) != 3 || lines[1] != sseStreamLineTooLarge {
		t.Fatalf("lines = %#v, want before, skip marker, after", lines)
	}
	if strings.Contains(lines[0], "after") || strings.Contains(lines[2], "before") {
		t.Fatalf("skipped line spliced events: %#v", lines)
	}
	if strings.Contains(lines[2], "x") {
		t.Fatalf("comment tail leaked into the next data line: %q", lines[2])
	}
}

// A newline inside an oversized data field is not a new event. The tail must
// stay inside the skipped event, or the next JSON would be parsed as a chunk.
func TestSSELineSplitterKeepsFoldedTailInsideSkippedEvent(t *testing.T) {
	const maxLine = 128
	body := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("x", maxLine) + "\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"poison\"}}]}\"}}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"after\"}}]}\n\n")
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Split(newSSELineSplitter(maxLine))
	scanner.Buffer(make([]byte, 0, 16), maxLine+1)

	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	var kept string
	skipped := 0
	for _, line := range lines {
		if line == sseStreamLineTooLarge {
			skipped++
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.Contains(line, "poison") {
			t.Fatalf("folded tail was parsed as its own event: %#v", lines)
		}
		kept += line
	}
	if skipped != 1 || !strings.Contains(kept, "after") {
		t.Fatalf("lines = %#v, want one skip marker then the next event", lines)
	}
}

// A skipped line with no later finish_reason and no recovered text is a cut,
// not a successful empty completion. The agent loop hard-exits consecutive
// empty responses; truncation recovery needs finish_reason=length.
func TestParseSSEStreamWithReasoningMarksEmptySkippedLineAsTruncated(t *testing.T) {
	const maxLine = 64
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	body := "data: " + strings.Repeat("z", maxLine+1) + "\n\n"
	response, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	if err != nil {
		t.Fatalf("one skipped line must not fail the turn: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("response = %#v", response)
	}
	choice := response.Choices[0]
	if choice.FinishReason != "length" {
		t.Fatalf("finish_reason = %q, want length so an empty skip is truncation", choice.FinishReason)
	}
	if strings.TrimSpace(choice.Message.Content) != "" || len(choice.Message.ToolCalls) != 0 {
		t.Fatalf("skipped payload leaked into the response: %#v", choice.Message)
	}
}

func TestParseSSEToResponseMarksEmptySkippedLineAsTruncated(t *testing.T) {
	const maxLine = 64
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	body := []byte("data: " + strings.Repeat("z", maxLine+1) + "\n\n")
	response, err := ParseSSEToResponse(body)
	if err != nil {
		t.Fatalf("ParseSSEToResponse: %v", err)
	}
	if response == nil || len(response.Choices) != 1 || response.Choices[0].FinishReason != "length" {
		t.Fatalf("response = %#v, want length", response)
	}
}

// Past the skip cap the scan must fail. Silently dropping every remaining
// line would return a short answer with no signal that most of the turn is gone.
func TestParseSSEStreamWithReasoningFailsAfterTooManySkippedLines(t *testing.T) {
	const maxLine = 32
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	var body strings.Builder
	for i := 0; i <= sseStreamMaxSkippedLines; i++ {
		body.WriteString("data: ")
		body.WriteString(strings.Repeat("x", maxLine+1))
		body.WriteString("\n\n")
	}
	body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"after\"}}]}\n\n")
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body.String()), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Fatalf("err = %v, want skipped-line cap", err)
	}
}

// Eight skipped events are still a recoverable cut. The ninth is the fuse.
func TestParseSSEStreamWithReasoningSkippedEventBoundary(t *testing.T) {
	const maxLine = 128
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	oversized := "data: " + strings.Repeat("x", maxLine+1) + "\n\n"
	var eight strings.Builder
	for i := 0; i < sseStreamMaxSkippedLines; i++ {
		eight.WriteString(oversized)
	}
	eight.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"after\"}}]}\n\n")
	resp, err := parseSSEStreamWithReasoning(strings.NewReader(eight.String()), nil, nil)
	if err != nil {
		t.Fatalf("%d skipped events must still succeed: %v", sseStreamMaxSkippedLines, err)
	}
	if resp == nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "after" {
		t.Fatalf("response = %#v, want the event after %d skips", resp, sseStreamMaxSkippedLines)
	}

	var nine strings.Builder
	for i := 0; i <= sseStreamMaxSkippedLines; i++ {
		nine.WriteString(oversized)
	}
	_, err = parseSSEStreamWithReasoning(strings.NewReader(nine.String()), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Fatalf("err = %v, want skipped-event cap", err)
	}
}

func TestParseSSEToResponseFailsAfterTooManySkippedEvents(t *testing.T) {
	const maxLine = 128
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	var body strings.Builder
	for i := 0; i <= sseStreamMaxSkippedLines; i++ {
		body.WriteString("data: ")
		body.WriteString(strings.Repeat("x", maxLine+1))
		body.WriteString("\n\n")
	}
	body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"after\"}}]}\n\n")
	_, err := ParseSSEToResponse([]byte(body.String()))
	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Fatalf("err = %v, want skipped-event cap", err)
	}
}

func TestParseSSEToResponseAllowsEightSkippedEvents(t *testing.T) {
	const maxLine = 128
	saved := sseStreamMaxLineBytes
	sseStreamMaxLineBytes = maxLine
	t.Cleanup(func() { sseStreamMaxLineBytes = saved })

	var body strings.Builder
	for i := 0; i < sseStreamMaxSkippedLines; i++ {
		body.WriteString("data: ")
		body.WriteString(strings.Repeat("x", maxLine+1))
		body.WriteString("\n\n")
	}
	body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"after\"},\"finish_reason\":\"stop\"}]}\n\n")
	resp, err := ParseSSEToResponse([]byte(body.String()))
	if err != nil {
		t.Fatalf("%d skipped events must still succeed: %v", sseStreamMaxSkippedLines, err)
	}
	if resp == nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "after" {
		t.Fatalf("response = %#v, want the event after %d skips", resp, sseStreamMaxSkippedLines)
	}
	if resp.Choices[0].FinishReason == "length" {
		t.Fatalf("a closed text turn was marked truncated: %#v", resp.Choices[0])
	}
}
