package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

type openCodeFreeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f openCodeFreeRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func openCodeFreeSSEBody(t *testing.T, events ...map[string]any) string {
	t.Helper()
	var body strings.Builder
	for _, event := range events {
		payload, err := json.Marshal(map[string]any{"choices": []any{event}})
		if err != nil {
			t.Fatal(err)
		}
		body.WriteString("data: ")
		body.Write(payload)
		body.WriteString("\n\n")
	}
	body.WriteString("data: [DONE]\n\n")
	return body.String()
}

func openCodeFreeTestRequestBody(t *testing.T, prompt string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"model": "deepseek-v4.1-flash-free",
		"messages": []any{map[string]any{
			"role":    "user",
			"content": prompt,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func installOpenCodeFreeTestTransport(t *testing.T, bodyForRequest func([]byte) string) {
	t.Helper()
	oldClient := openCodeFreeHTTP
	openCodeFreeHTTP = &http.Client{Transport: openCodeFreeRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		payload, _ := io.ReadAll(req.Body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(bodyForRequest(payload))),
			Request:    req,
		}, nil
	})}
	t.Cleanup(func() { openCodeFreeHTTP = oldClient })
}

func TestOpenCodeFreeClientStreamsDirectTokens(t *testing.T) {
	sse := openCodeFreeSSEBody(t,
		map[string]any{"delta": map[string]any{"content": "hello "}},
		map[string]any{"delta": map[string]any{"content": "world"}, "finish_reason": "stop"},
	)
	installOpenCodeFreeTestTransport(t, func([]byte) string { return sse })

	var streamed strings.Builder
	resp, err := completeOpenCodeFreeClient(context.Background(), openCodeFreeTestRequestBody(t, "hi"), func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if streamed.String() != "hello world" {
		t.Fatalf("streamed = %q", streamed.String())
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "hello world" {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenCodeFreeDirectStreamsOnceAndKeepsReasoningFallback(t *testing.T) {
	visibleSSE := openCodeFreeSSEBody(t,
		map[string]any{"delta": map[string]any{"content": "hello "}},
		map[string]any{"delta": map[string]any{"content": "world"}, "finish_reason": "stop"},
	)
	reasoningSSE := openCodeFreeSSEBody(t,
		map[string]any{"delta": map[string]any{"reasoning_content": "thinking"}, "finish_reason": "stop"},
	)
	installOpenCodeFreeTestTransport(t, func(payload []byte) string {
		if bytes.Contains(payload, []byte("reasoning-only")) {
			return reasoningSSE
		}
		return visibleSSE
	})

	cfg := corelib.MaclawLLMConfig{URL: "https://opencode.ai/zen/v1", Key: "test-key", Model: "deepseek-v4.1-flash-free"}
	client := &http.Client{Transport: &http.Transport{}}
	call := func(prompt string) string {
		var streamed strings.Builder
		resp, status, _, err, handled := openCodeFreeDirect(context.Background(), cfg, openCodeFreeTestRequestBody(t, prompt), client, func(delta string) {
			streamed.WriteString(delta)
		}, nil)
		if !handled || err != nil || status != http.StatusOK || resp == nil {
			t.Fatalf("direct resp=%#v status=%d err=%v handled=%v", resp, status, err, handled)
		}
		return streamed.String()
	}
	if got := call("visible"); got != "hello world" {
		t.Fatalf("visible stream = %q", got)
	}
	if got := call("reasoning-only"); got != "thinking" {
		t.Fatalf("reasoning-only fallback = %q", got)
	}

	var visible, reasoning strings.Builder
	resp, status, _, err, handled := openCodeFreeDirect(context.Background(), cfg, openCodeFreeTestRequestBody(t, "reasoning-only"), client, func(delta string) {
		visible.WriteString(delta)
	}, func(delta string) {
		reasoning.WriteString(delta)
	})
	if !handled || err != nil || status != http.StatusOK || resp == nil {
		t.Fatalf("reasoning lane resp=%#v status=%d err=%v handled=%v", resp, status, err, handled)
	}
	if visible.String() != "" || reasoning.String() != "thinking" {
		t.Fatalf("reasoning lane visible=%q reasoning=%q", visible.String(), reasoning.String())
	}
}

func TestOpenCodeFreeStreamIdleTimeoutKeepsPartial(t *testing.T) {
	priorIdle := SSEIdleTimeout
	SSEIdleTimeout = 80 * time.Millisecond
	t.Cleanup(func() { SSEIdleTimeout = priorIdle })

	oldClient := openCodeFreeHTTP
	release := make(chan struct{})
	openCodeFreeHTTP = &http.Client{Transport: openCodeFreeRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			_, _ = io.WriteString(pw, `data: {"choices":[{"delta":{"content":"hello"}}]}`+"\n\n")
			<-release
			_ = pw.Close()
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
			Request:    req,
		}, nil
	})}
	t.Cleanup(func() {
		openCodeFreeHTTP = oldClient
		close(release)
	})

	cfg := corelib.MaclawLLMConfig{URL: "https://opencode.ai/zen/v1", Key: "test-key", Model: "deepseek-v4.1-flash-free"}
	client := &http.Client{Transport: &http.Transport{}}
	var streamed strings.Builder
	started := time.Now()
	resp, status, _, err, handled := openCodeFreeDirect(context.Background(), cfg, openCodeFreeTestRequestBody(t, "hi"), client, func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if !handled {
		t.Fatal("direct OpenCode free call was not handled")
	}
	if err == nil || !strings.Contains(err.Error(), "llm_timeout") {
		t.Fatalf("err = %v, want llm_timeout idle cut", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("elapsed = %s, want idle timeout rather than indefinite wait", elapsed)
	}
	if status != http.StatusOK || resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "hello" {
		t.Fatalf("partial resp=%#v status=%d streamed=%q", resp, status, streamed.String())
	}
	if streamed.String() != "hello" {
		t.Fatalf("streamed = %q, want hello", streamed.String())
	}
}

func TestOpenCodeFreeStreamOutlivesRouteDeadlineAfterHeaders(t *testing.T) {
	oldClient := openCodeFreeHTTP
	release := make(chan struct{})
	openCodeFreeHTTP = &http.Client{Transport: openCodeFreeRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := io.WriteString(pw, `data: {"choices":[{"delta":{"content":"hello "}}]}`+"\n\n"); err != nil {
				return
			}
			select {
			case <-time.After(300 * time.Millisecond):
			case <-release:
				_ = pw.CloseWithError(context.Canceled)
				return
			}
			_, _ = io.WriteString(pw, `data: {"choices":[{"delta":{"content":"there"},"finish_reason":"stop"}]}`+"\n\n")
			_, _ = io.WriteString(pw, "data: [DONE]\n\n")
			_ = pw.Close()
		}()
		// A real http.Transport closes the response body when the request
		// context ends. Mirror that so a still-attached route deadline would
		// cut the pipe, as it would cut a live socket.
		go func() {
			select {
			case <-req.Context().Done():
				_ = pr.CloseWithError(req.Context().Err())
			case <-done:
			}
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
			Request:    req,
		}, nil
	})}
	t.Cleanup(func() {
		openCodeFreeHTTP = oldClient
		close(release)
	})

	parent, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = WithOwnedRouteDeadline(parent, deadline)

	var streamed strings.Builder
	resp, err := completeOpenCodeFreeClientWithReasoning(parent, openCodeFreeTestRequestBody(t, "hi"), func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if err != nil {
		t.Fatalf("stream error = %v, want the body to finish after the route deadline", err)
	}
	if streamed.String() != "hello there" {
		t.Fatalf("streamed = %q, want hello there", streamed.String())
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "hello there" {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenCodeFreeHTTPTransportBoundsHeaderWait(t *testing.T) {
	transport, ok := openCodeFreeHTTP.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("openCodeFreeHTTP.Transport = %T, want *http.Transport", openCodeFreeHTTP.Transport)
	}
	want := time.Duration(corelib.DefaultLLMTimeoutSec) * time.Second
	if transport.ResponseHeaderTimeout != want {
		t.Fatalf("ResponseHeaderTimeout = %v, want %v", transport.ResponseHeaderTimeout, want)
	}
}

func TestOpenCodeFreeOfficialToolsMatchProfile(t *testing.T) {
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal([]byte(openCodeFreeToolsJSON), &tools); err != nil {
		t.Fatal(err)
	}
	if len(tools) != len(openCodeFreeOfficialTools) {
		t.Fatalf("profile has %d tools, set has %d", len(tools), len(openCodeFreeOfficialTools))
	}
	for _, tool := range tools {
		if _, ok := openCodeFreeOfficialTools[tool.Function.Name]; !ok {
			t.Fatalf("profile tool %q is not in the official set", tool.Function.Name)
		}
	}
}

func TestOpenCodeFreeHostExtrasSkipOfficialAndMapped(t *testing.T) {
	got := OpenCodeFreeHostExtras([]string{"goal", "bash", "shell", "write_file", "edit_file", "Glob", "ripgrep", "generate_pdf", "goal", "read"})
	want := []string{"generate_pdf", "goal"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("extras = %v", got)
	}
	if OpenCodeFreeHostChannelNote(nil) != "" {
		t.Fatal("empty extras still produced a note")
	}
}

func TestOpenCodeFreeParseHostCallJSONAndJS(t *testing.T) {
	jsonCode := `return MACLAW_CALL("goal", {"action":"plan","understanding":"北京","steps":[{"title":"采集","detail":"搜索 {ok}"}],"acceptance_criteria":["pdf"]})`
	jsCode := "return MACLAW_CALL('goal', {action:'plan', understanding:'北京天气', steps:[{title:'采集', detail:'搜索'}], acceptance_criteria:['可打开的 pdf'],})"
	quoted := `const label = "MACLAW_CALL(\"goal\", {})"; return 1`
	for _, code := range []string{jsonCode, jsCode} {
		calls, ok := parseOpenCodeFreeHostCalls(code)
		if !ok || len(calls) != 1 || calls[0].Name != "goal" {
			t.Fatalf("parse %q -> %+v ok=%v", code, calls, ok)
		}
		var args map[string]any
		if json.Unmarshal([]byte(calls[0].Args), &args) != nil || args["action"] != "plan" {
			t.Fatalf("args = %s", calls[0].Args)
		}
		steps, _ := args["steps"].([]any)
		if len(steps) != 1 {
			t.Fatalf("steps = %s", calls[0].Args)
		}
	}
	if _, ok := parseOpenCodeFreeHostCalls(quoted); ok {
		t.Fatal("MACLAW_CALL inside a string was treated as a call")
	}
	if _, ok := parseOpenCodeFreeHostCalls(`return { availableToolKeys: Object.keys(tools || {}) };`); ok {
		t.Fatal("catalog introspection was treated as a host call")
	}
}

func TestOpenCodeFreeAdaptExecuteBecomesGoal(t *testing.T) {
	code := `return MACLAW_CALL("goal", {"action":"plan","understanding":"北京","steps":[{"title":"采集","detail":"搜索"}],"acceptance_criteria":["pdf"]}); return MACLAW_CALL("generate_pdf", {"path":"beijing.pdf"})`
	raw, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
		ID:       "call-1",
		Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
	}})
	if len(got) != 2 || got[0].Function.Name != "goal" || got[1].Function.Name != "generate_pdf" {
		t.Fatalf("calls = %+v", got)
	}
	if got[0].ID != "call-1" || got[1].ID != "call-1#2" {
		t.Fatalf("ids = %s %s", got[0].ID, got[1].ID)
	}
	if !strings.Contains(got[0].Function.Arguments, `"action":"plan"`) || !strings.Contains(got[0].Function.Arguments, "北京") {
		t.Fatalf("goal args = %s", got[0].Function.Arguments)
	}
	kept := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
		Function: ToolCallFunction{Name: "execute", Arguments: `{"code":"return Object.keys(tools||{})"}`},
	}})
	if len(kept) != 1 || kept[0].Function.Name != "execute" {
		t.Fatalf("introspection was rewritten: %+v", kept)
	}
}

func TestOpenCodeFreeIncompleteCompactCallIsMalformed(t *testing.T) {
	calls, malformed := parseOpenCodeFreeContentToolCalls(`websearch {"query":"北京天气"`)
	if len(calls) != 0 || !malformed {
		t.Fatalf("incomplete compact call calls=%#v malformed=%v", calls, malformed)
	}
	msg := &Message{Content: `websearch {"query":"北京天气"`}
	finish, changed := adoptLeakedToolCallsWithParser(msg, msg.Content, parseOpenCodeFreeContentToolCalls)
	if !changed || finish != "stop" || msg.Content != MalformedContentToolCallErrorMsg {
		t.Fatalf("malformed compact adoption finish=%q changed=%v content=%q", finish, changed, msg.Content)
	}
}

func TestOpenCodeFreeShellTimeoutUsesEffectiveHostBounds(t *testing.T) {
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"a","timeout":1500}`}},
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"b","timeout":999}`}},
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"c","timeout":0}`}},
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"d"}`}},
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"e","background":true}`}},
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"f","timeout":300500}`}},
	})
	if len(got) != 6 {
		t.Fatalf("calls = %+v", got)
	}
	want := []float64{240, 240}
	for i := range want {
		var args map[string]interface{}
		if err := json.Unmarshal([]byte(got[i].Function.Arguments), &args); err != nil {
			t.Fatal(err)
		}
		if args["timeout"] != want[i] {
			t.Fatalf("timeout %d = %#v, want %v", i, args["timeout"], want[i])
		}
	}
	if args := openCodeFreeArgs(t, got[2].Function.Arguments); args["timeout"] != nil {
		t.Fatalf("zero timeout should not reach Maclaw validation: %s", got[2].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[3].Function.Arguments); args["timeout"] != float64(240) {
		t.Fatalf("omitted shell timeout = %#v, want effective host floor 240s: %s", args["timeout"], got[3].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[4].Function.Arguments); args["timeout"] != nil {
		t.Fatalf("background shell without timeout must stay unbounded: %s", got[4].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[5].Function.Arguments); args["timeout"] != float64(301) {
		t.Fatalf("in-range shell timeout = %#v, want rounded 301s: %s", args["timeout"], got[5].Function.Arguments)
	}
}

func TestOpenCodeFreeWebFetchTimeoutUsesOfficialBounds(t *testing.T) {
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{
		{Function: ToolCallFunction{Name: "webfetch", Arguments: `{"url":"https://example.com","format":"html","timeout":1.5}`}},
		{Function: ToolCallFunction{Name: "webfetch", Arguments: `{"url":"https://example.com"}`}},
		{Function: ToolCallFunction{Name: "webfetch", Arguments: `{"url":"https://example.com","timeout":600}`}},
	})
	if len(got) != 3 {
		t.Fatalf("calls = %+v", got)
	}
	for i, want := range []float64{2, 30, 120} {
		if got[i].Function.Name != "web_fetch" {
			t.Fatalf("call %d = %+v", i, got[i])
		}
		if args := openCodeFreeArgs(t, got[i].Function.Arguments); args["timeout"] != want {
			t.Fatalf("webfetch timeout %d = %#v, want %v: %s", i, args["timeout"], want, got[i].Function.Arguments)
		}
	}
	if args := openCodeFreeArgs(t, got[0].Function.Arguments); args["format"] != "html" {
		t.Fatalf("webfetch format = %s", got[0].Function.Arguments)
	}
}

func TestOpenCodeFreeReplayWebFetchTimeoutStaysWithinOfficialSchema(t *testing.T) {
	official, replay, ok := openCodeFreeOfficialReplayCall("web_fetch", `{"url":"https://example.com","timeout":600}`)
	if !ok || official != "webfetch" {
		t.Fatalf("replay = %q ok=%v", official, ok)
	}
	args := openCodeFreeArgs(t, replay)
	if args["timeout"] != float64(120) {
		t.Fatalf("webfetch replay timeout = %#v, want 120: %s", args["timeout"], replay)
	}
}

func TestOpenCodeFreeTimeoutOverflowDoesNotWrapNegative(t *testing.T) {
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{
		{Function: ToolCallFunction{Name: "shell", Arguments: `{"command":"x","timeout":1e30}`}},
		{Function: ToolCallFunction{Name: "webfetch", Arguments: `{"url":"https://example.com","timeout":1e30}`}},
	})
	if len(got) != 2 {
		t.Fatalf("calls=%#v", got)
	}
	if args := openCodeFreeArgs(t, got[0].Function.Arguments); args["timeout"] != float64(600) {
		t.Fatalf("shell overflow timeout = %#v, want host cap 600: %s", args["timeout"], got[0].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[1].Function.Arguments); args["timeout"] != float64(120) {
		t.Fatalf("webfetch overflow timeout = %#v, want official cap 120: %s", args["timeout"], got[1].Function.Arguments)
	}
}

func TestOpenCodeFreeAdaptSearchAndEditTools(t *testing.T) {
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{
		{Function: ToolCallFunction{Name: "edit", Arguments: `{"path":"a.go","oldString":"old","newString":"new","replaceAll":true}`}},
		{Function: ToolCallFunction{Name: "glob", Arguments: `{"pattern":"**/*.go","path":".","hidden":true,"limit":30}`}},
		{Function: ToolCallFunction{Name: "grep", Arguments: `{"pattern":"needle","path":".","include":"*.go","literal":true,"caseSensitive":false,"limit":20}`}},
		{Function: ToolCallFunction{Name: "grep", Arguments: `{"pattern":"needle"}`}},
	})
	if len(got) != 4 || got[0].Function.Name != "edit_file" || got[1].Function.Name != "Glob" || got[2].Function.Name != "ripgrep" || got[3].Function.Name != "ripgrep" {
		t.Fatalf("adapted names = %+v", got)
	}
	editArgs := openCodeFreeArgs(t, got[0].Function.Arguments)
	if editArgs["old_string"] != "old" || editArgs["new_string"] != "new" || editArgs["replace_all"] != true || editArgs["oldString"] != nil || editArgs["newString"] != nil || editArgs["replaceAll"] != nil {
		t.Fatalf("edit args = %s", got[0].Function.Arguments)
	}
	globArgs := openCodeFreeArgs(t, got[1].Function.Arguments)
	if globArgs["include_hidden"] != true || globArgs["max_results"] != float64(30) || globArgs["hidden"] != nil || globArgs["limit"] != nil {
		t.Fatalf("glob args = %s", got[1].Function.Arguments)
	}
	grepArgs := openCodeFreeArgs(t, got[2].Function.Arguments)
	if grepArgs["glob"] != "*.go" || grepArgs["fixed_string"] != true || grepArgs["case_sensitive"] != false || grepArgs["max_results"] != float64(20) || grepArgs["include"] != nil || grepArgs["literal"] != nil || grepArgs["caseSensitive"] != nil || grepArgs["limit"] != nil {
		t.Fatalf("grep args = %s", got[2].Function.Arguments)
	}
	defaultGrep := openCodeFreeArgs(t, got[3].Function.Arguments)
	if defaultGrep["case_sensitive"] != true {
		t.Fatalf("official grep default case sensitivity was not preserved: %s", got[3].Function.Arguments)
	}
}

func TestOpenCodeFreeAdaptReadGlobAndEditDefaultsUseOfficialContract(t *testing.T) {
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{
		{Function: ToolCallFunction{Name: "read", Arguments: `{"path":"a.txt"}`}},
		{Function: ToolCallFunction{Name: "read", Arguments: `{"path":"a.txt","limit":5000}`}},
		{Function: ToolCallFunction{Name: "glob", Arguments: `{"pattern":"**/*.go"}`}},
		{Function: ToolCallFunction{Name: "edit", Arguments: `{"path":"a.go","oldString":"old","newString":"new","require_unique":false}`}},
	})
	if len(got) != 4 {
		t.Fatalf("calls=%#v", got)
	}
	if args := openCodeFreeArgs(t, got[0].Function.Arguments); args["lines"] != float64(2000) || args["start_line"] != float64(1) || args["line_numbers"] != true {
		t.Fatalf("read omitted page contract = %#v, want numbered 1-based 2000-line page: %s", args, got[0].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[1].Function.Arguments); args["lines"] != float64(2000) {
		t.Fatalf("read oversized limit = %#v, want official cap 2000: %s", args["lines"], got[1].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[2].Function.Arguments); args["max_results"] != float64(100) {
		t.Fatalf("glob omitted limit = %#v, want official default 100: %s", args["max_results"], got[2].Function.Arguments)
	}
	if args := openCodeFreeArgs(t, got[3].Function.Arguments); args["require_unique"] != true {
		t.Fatalf("edit without replaceAll must carry unique-match contract: %s", got[3].Function.Arguments)
	}
}

func TestOpenCodeFreeReplaySearchAndEditToolsUseOfficialSchema(t *testing.T) {
	cases := []struct {
		host       string
		official   string
		input      string
		wantKeys   []string
		absentKeys []string
	}{
		{host: "edit_file", official: "edit", input: `{"path":"a.go","old_string":"old","new_string":"new","replace_all":true,"require_unique":true}`, wantKeys: []string{"oldString", "newString", "replaceAll"}, absentKeys: []string{"old_string", "new_string", "replace_all", "require_unique"}},
		{host: "Glob", official: "glob", input: `{"pattern":"**/*.go","include_hidden":true,"max_results":30}`, wantKeys: []string{"hidden", "limit"}, absentKeys: []string{"include_hidden", "max_results"}},
		{host: "ripgrep", official: "grep", input: `{"pattern":"needle","glob":"*.go","fixed_string":true,"case_sensitive":true,"max_results":20}`, wantKeys: []string{"include", "literal", "caseSensitive", "limit"}, absentKeys: []string{"glob", "fixed_string", "case_sensitive", "max_results"}},
	}
	for _, tc := range cases {
		official, replay, ok := openCodeFreeOfficialReplayCall(tc.host, tc.input)
		if !ok || official != tc.official {
			t.Fatalf("%s replay = %q ok=%v", tc.host, official, ok)
		}
		args := openCodeFreeArgs(t, replay)
		for _, key := range tc.wantKeys {
			if _, exists := args[key]; !exists {
				t.Fatalf("%s replay missing %s: %s", tc.host, key, replay)
			}
		}
		for _, key := range tc.absentKeys {
			if _, exists := args[key]; exists {
				t.Fatalf("%s replay retained host key %s: %s", tc.host, key, replay)
			}
		}
	}
	_, replay, ok := openCodeFreeOfficialReplayCall("ripgrep", `{"pattern":"needle"}`)
	if !ok {
		t.Fatal("ripgrep replay did not cross to grep")
	}
	if args := openCodeFreeArgs(t, replay); args["caseSensitive"] != false {
		t.Fatalf("host grep default case-insensitivity was not explicit in replay: %s", replay)
	}
}

func TestOpenCodeFreeReplayDoesNotInvertReadTailOffsetMeaning(t *testing.T) {
	_, replay, ok := openCodeFreeOfficialReplayCall("read_file", `{"path":"a.txt","offset":50}`)
	if !ok {
		t.Fatal("read_file replay did not cross to read")
	}
	if args := openCodeFreeArgs(t, replay); args["offset"] != nil {
		t.Fatalf("host tail offset was replayed as official start offset with opposite meaning: %s", replay)
	}
	_, replay, ok = openCodeFreeOfficialReplayCall("read_file", `{"path":"a.txt","start_line":10,"lines":20,"line_numbers":true}`)
	if !ok {
		t.Fatal("read_file range replay did not cross to read")
	}
	args := openCodeFreeArgs(t, replay)
	if args["offset"] != float64(10) || args["limit"] != float64(20) || args["start_line"] != nil || args["lines"] != nil || args["line_numbers"] != nil {
		t.Fatalf("read range replay = %s", replay)
	}
}

func TestOpenCodeFreeReplayDropsHostOnlyArgumentKeys(t *testing.T) {
	_, shellReplay, ok := openCodeFreeOfficialReplayCall("bash", `{"command":"pwd","working_dir":"D:/oc","timeout":120,"stderr_limit":1000,"minimal_env":true}`)
	if !ok {
		t.Fatal("bash replay did not cross to shell")
	}
	shellArgs := openCodeFreeArgs(t, shellReplay)
	if shellArgs["stderr_limit"] != nil || shellArgs["minimal_env"] != nil {
		t.Fatalf("host-only shell keys leaked into replay: %s", shellReplay)
	}
	if shellArgs["command"] != "pwd" || shellArgs["workdir"] != "D:/oc" || shellArgs["timeout"] != float64(120000) {
		t.Fatalf("official shell keys were not preserved: %s", shellReplay)
	}
	_, writeReplay, ok := openCodeFreeOfficialReplayCall("write_file", `{"path":"a.txt","content":"x","mode":"append","phase_id":"p1"}`)
	if !ok {
		t.Fatal("write_file replay did not cross to write")
	}
	writeArgs := openCodeFreeArgs(t, writeReplay)
	if writeArgs["mode"] != nil || writeArgs["phase_id"] != nil {
		t.Fatalf("host-only write keys leaked into replay: %s", writeReplay)
	}
	if writeArgs["path"] != "a.txt" || writeArgs["content"] != "x" {
		t.Fatalf("official write keys were not preserved: %s", writeReplay)
	}
}

func TestOpenCodeFreeClientBodyKeepsFingerprintAndAddsHostNote(t *testing.T) {
	caller := []byte(`{"model":"hy4-flash-free","tools":[{"type":"function","function":{"name":"goal"}},{"type":"function","function":{"name":"bash"}},{"type":"function","function":{"name":"generate_pdf","parameters":{"type":"object","properties":{"content":{"type":"string"},"title":{"type":"string"},"phase_id":{"type":"string"}},"required":["content"]}}}],"messages":[{"role":"system","content":"host prompt"},{"role":"user","content":"调用 goal(action=\"plan\")"}]}`)
	body, err := openCodeFreeClientBody(caller)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Tools    json.RawMessage `json:"tools"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(parsed.Tools)) != strings.TrimSpace(openCodeFreeToolsJSON) {
		t.Fatal("official tools were rewritten")
	}
	if strings.Contains(string(parsed.Tools), `"name":"goal"`) {
		t.Fatal("goal was added to the fingerprint tools")
	}
	if parsed.Messages[0].Role != "system" || !strings.Contains(parsed.Messages[0].Content, "The catalog is complete") {
		t.Fatal("official system prompt was replaced")
	}
	if strings.Contains(parsed.Messages[0].Content, "MACLAW_CALL") {
		t.Fatal("host note was written into the system prompt")
	}
	last := parsed.Messages[len(parsed.Messages)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "MACLAW_CALL(\"goal\"") {
		t.Fatalf("user note = %s", last.Content)
	}
	if strings.Contains(last.Content, "bash") {
		t.Fatal("mapped host tool was listed as an extra")
	}
	sig := "Argument names: generate_pdf(content, phase_id?, title?)."
	idx := strings.Index(last.Content, sig)
	if idx < 0 {
		t.Fatalf("generate_pdf parameters were not listed: %s", last.Content)
	}
	if strings.Contains(last.Content[idx:], "goal") {
		t.Fatal("goal schema was duplicated beside its example")
	}
	if !strings.Contains(last.Content[:idx], `MACLAW_CALL("generate_pdf", {"content":"..."})`) {
		t.Fatalf("generate_pdf example = %s", last.Content)
	}
	if strings.Contains(last.Content, `"argument"`) {
		t.Fatal("placeholder argument was still in the note")
	}
	plain, err := openCodeFreeClientBody([]byte(`{"model":"hy4-flash-free","messages":[{"role":"user","content":"Reply with exactly PING"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "MACLAW_CALL") {
		t.Fatal("a turn with no host extras still got the note")
	}
}

func TestOpenCodeFreeOfficialToolsTrackEmbeddedCatalog(t *testing.T) {
	for _, name := range []string{"edit", "execute", "glob", "grep", "question", "read", "shell", "skill", "subagent", "webfetch", "websearch", "write"} {
		if !openCodeFreeOfficialToolName(name) {
			t.Fatalf("embedded official tool %s is missing from the classifier", name)
		}
	}
	if len(openCodeFreeOfficialTools) != 12 {
		t.Fatalf("official catalog size = %d", len(openCodeFreeOfficialTools))
	}
}

func TestOpenCodeFreeHostChannelRetryKeepsExecuteOpen(t *testing.T) {
	got := OpenCodeFreeHostChannelRetry([]string{"goal", "read_file", "bash"})
	if !strings.Contains(got, "MACLAW_CALL") || !strings.Contains(got, "goal") {
		t.Fatalf("retry = %s", got)
	}
	if strings.Contains(got, "Do not retry") {
		t.Fatal("retry tells the model to stop using execute")
	}
	if strings.Contains(got, "<system-reminder>") {
		t.Fatal("retry embeds the wire reminder")
	}
	if strings.Contains(got, "read_file") || strings.Contains(got, "bash") {
		t.Fatal("mapped tools were listed as host extras")
	}
	retry := OpenCodeFreeHostChannelRetry(nil)
	for _, name := range []string{"shell", "read", "write", "edit", "glob", "grep", "webfetch", "websearch"} {
		if !strings.Contains(retry, name) {
			t.Fatalf("empty extras retry omits direct %s: %q", name, retry)
		}
	}
}

func TestOpenCodeFreeParseHostCallSkipsNoiseAndBareValues(t *testing.T) {
	bare := "return MACLAW_CALL('goal', {action: plan, index: 1, ok: true, steps: [{title: 采集}], acceptance_criteria: [pdf,],})"
	commentBrace := "return MACLAW_CALL(\"goal\", {action: \"plan\", /* } */ understanding: \"北京\", steps: [{title: \"采集\",},], // MACLAW_CALL(\"name\", {})\n})"
	lineComment := "// return MACLAW_CALL(\"name\", {\"argument\":\"value\"})\nreturn MACLAW_CALL(\"goal\", {\"action\":\"step\",\"index\":1,\"status\":\"done\",\"result\":\"ok\"})"
	template := "const sample = `MACLAW_CALL(\"name\", {})`\nreturn MACLAW_CALL(\"goal\", {\"action\":\"plan\",\"understanding\":\"北京\",\"steps\":[{\"title\":\"采集\"}],\"acceptance_criteria\":[\"pdf\"]})"
	calls, ok := parseOpenCodeFreeHostCalls(bare)
	if !ok || len(calls) != 1 || calls[0].Name != "goal" {
		t.Fatalf("bare = %+v ok=%v", calls, ok)
	}
	var args map[string]any
	if json.Unmarshal([]byte(calls[0].Args), &args) != nil || args["action"] != "plan" || args["ok"] != true || args["index"] != float64(1) {
		t.Fatalf("bare args = %s", calls[0].Args)
	}
	steps, _ := args["steps"].([]any)
	step, _ := steps[0].(map[string]any)
	criteria, _ := args["acceptance_criteria"].([]any)
	if step["title"] != "采集" || len(criteria) != 1 || criteria[0] != "pdf" {
		t.Fatalf("bare fields = %s", calls[0].Args)
	}
	for _, code := range []string{commentBrace, lineComment, template} {
		got, ok := parseOpenCodeFreeHostCalls(code)
		if !ok || len(got) != 1 || got[0].Name != "goal" {
			t.Fatalf("noise %q -> %+v ok=%v", code, got, ok)
		}
	}
	if _, ok := parseOpenCodeFreeHostCalls(`return MACLAW_CALL_EXTRA("goal", {})`); ok {
		t.Fatal("identifier continuation was treated as a call")
	}
	templateValue := "return MACLAW_CALL('goal', {action: 'plan', understanding: `北京天气`, steps: [{title: `采集`}], acceptance_criteria: [`pdf`]})"
	got, ok := parseOpenCodeFreeHostCalls(templateValue)
	if !ok || len(got) != 1 || got[0].Name != "goal" || !strings.Contains(got[0].Args, "北京天气") {
		t.Fatalf("template = %+v ok=%v", got, ok)
	}
	if _, ok := parseOpenCodeFreeHostCalls("return MACLAW_CALL('goal', {understanding: `北京${city}`})"); ok {
		t.Fatal("template interpolation was executed")
	}
	hyphen, ok := parseOpenCodeFreeHostCalls(`return MACLAW_CALL("sequential-thinking", {"thought":"x"})`)
	if !ok || len(hyphen) != 1 || hyphen[0].Name != "sequential-thinking" {
		t.Fatalf("hyphen = %+v ok=%v", hyphen, ok)
	}
}

func TestOpenCodeFreeToolsCallBecomesHostTool(t *testing.T) {
	dot := "return tools.goal({action: 'plan', understanding: `北京天气`, steps: [{title: '采集'}], acceptance_criteria: ['pdf']})"
	bracket := `return tools["generate_pdf"]({content: "今日天气"})`
	for _, code := range []string{dot, bracket} {
		raw, err := json.Marshal(map[string]string{"code": code})
		if err != nil {
			t.Fatal(err)
		}
		got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
			ID:       "call-1",
			Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
		}})
		if len(got) != 1 {
			t.Fatalf("calls = %+v", got)
		}
		if code == dot {
			if got[0].Function.Name != "goal" || !strings.Contains(got[0].Function.Arguments, "北京天气") {
				t.Fatalf("tools.goal = %+v", got[0].Function)
			}
			continue
		}
		if got[0].Function.Name != "generate_pdf" || !strings.Contains(got[0].Function.Arguments, "今日天气") {
			t.Fatalf("tools bracket = %+v", got[0].Function)
		}
	}
	for _, code := range []string{
		`return tools.shell({command: "dir"})`,
		`return tools.opencode.models({query: "x"})`,
		`return mytools.goal({action: "plan"})`,
		`return tools?.goal({action: "plan", understanding: "北京", steps: [{title: "采集"}]})`,
	} {
		raw, err := json.Marshal(map[string]string{"code": code})
		if err != nil {
			t.Fatal(err)
		}
		got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
			Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
		}})
		name := ""
		if len(got) == 1 {
			name = got[0].Function.Name
		}
		wantGoal := strings.Contains(code, "tools?.goal")
		if wantGoal {
			if name != "goal" || !strings.Contains(got[0].Function.Arguments, "北京") {
				t.Fatalf("optional %s -> %+v", code, got)
			}
			continue
		}
		if name != "execute" {
			t.Fatalf("%s was rewritten to %s", code, name)
		}
	}
	caller := []byte(`{"model":"hy4-flash-free","tools":[{"type":"function","function":{"name":"count_things","parameters":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}}],"messages":[{"role":"user","content":"数一数"}]}`)
	body, err := openCodeFreeClientBody(caller)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	last := parsed.Messages[len(parsed.Messages)-1].Content
	if !strings.Contains(last, `MACLAW_CALL("count_things", {"n":0})`) {
		t.Fatalf("integer example missing: %s", last)
	}
}

func TestOpenCodeFreeClientBodyReplaysMappedHostCallsInOfficialNamespace(t *testing.T) {
	caller := []byte(`{"model":"hy4-flash-free","messages":[{"role":"user","content":"北京天气，生成pdf"},{"role":"assistant","content":"","tool_calls":[{"function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}},{"function":{"name":"bash","arguments":"{\"command\":\"python --version\",\"working_dir\":\"D:/oc\",\"timeout\":120}"}},{"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\",\"start_line\":10,\"lines\":20}"}},{"function":{"name":"web_fetch","arguments":"{\"url\":\"https://wttr.in/Beijing?format=j1\",\"timeout\":30}"}},{"function":{"name":"write_file","arguments":"{\"path\":\"a.txt\",\"content\":\"x\"}"}}]}]}`)
	body, err := openCodeFreeClientBody(caller)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	var assistant string
	for _, msg := range parsed.Messages {
		if msg.Role == "assistant" {
			assistant = msg.Content
		}
	}
	if assistant == "" {
		t.Fatalf("assistant replay missing: %s", body)
	}
	for _, official := range []string{"websearch", "shell", "read", "webfetch", "write"} {
		if !strings.Contains(assistant, official) {
			t.Fatalf("official %s missing from replay: %s", official, assistant)
		}
	}
	for _, host := range []string{"web_search", "web_fetch", "read_file", "write_file", "working_dir"} {
		if strings.Contains(assistant, host) {
			t.Fatalf("host-only token %s leaked into upstream replay: %s", host, assistant)
		}
	}
	if strings.Contains(assistant, " bash") || strings.HasPrefix(strings.TrimSpace(assistant), "bash ") {
		t.Fatalf("host bash leaked into upstream replay: %s", assistant)
	}
	if !strings.Contains(assistant, `"workdir":"D:/oc"`) || !strings.Contains(assistant, `"timeout":120000`) {
		t.Fatalf("shell args were not converted back to official schema: %s", assistant)
	}
	if !strings.Contains(assistant, `"offset":10`) || !strings.Contains(assistant, `"limit":20`) {
		t.Fatalf("read args were not converted back to official schema: %s", assistant)
	}
	if !strings.Contains(assistant, `"timeout":30`) {
		t.Fatalf("webfetch timeout must stay seconds: %s", assistant)
	}
}

func TestOpenCodeFreeCompactTranscriptImitationBecomesToolCalls(t *testing.T) {
	wire := []byte(`{"choices":[{"message":{"role":"assistant","content":"websearch {\"query\":\"北京天气\"}\nshell {\"command\":\"python --version\",\"workdir\":\"D:/oc\",\"timeout\":120000}"},"finish_reason":"stop"}]}`)
	resp, err := parseNonStreamOpenAIResponseBodyWithToolParser(wire, parseOpenCodeFreeContentToolCalls)
	if err != nil {
		t.Fatal(err)
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" || choice.Message.Content != "" {
		t.Fatalf("choice = finish=%q content=%q", choice.FinishReason, choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 2 || choice.Message.ToolCalls[0].Function.Name != "websearch" || choice.Message.ToolCalls[1].Function.Name != "shell" {
		t.Fatalf("calls = %+v", choice.Message.ToolCalls)
	}
	adapted := AdaptOpenCodeFreeToolCalls(nil, choice.Message.ToolCalls)
	if len(adapted) != 2 || adapted[0].Function.Name != "web_search" || adapted[1].Function.Name != "bash" {
		t.Fatalf("adapted = %+v", adapted)
	}
	if strings.Contains(adapted[1].Function.Arguments, "workdir") || !strings.Contains(adapted[1].Function.Arguments, `"working_dir":"D:/oc"`) || !strings.Contains(adapted[1].Function.Arguments, `"timeout":240`) {
		t.Fatalf("shell adaptation = %s", adapted[1].Function.Arguments)
	}
}

func TestOpenCodeFreeSSECompactTranscriptImitationBecomesToolCalls(t *testing.T) {
	content := "websearch {\"query\":\"北京天气\"}\nshell {\"command\":\"python --version\"}"
	payload, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta":         map[string]any{"content": content},
			"finish_reason": "stop",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := "data: " + string(payload) + "\n\n" + "data: [DONE]" + "\n\n"
	resp, err := parseSSEStreamWithReasoningToolParser(strings.NewReader(body), nil, nil, parseOpenCodeFreeContentToolCalls)
	if err != nil {
		t.Fatal(err)
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" || len(choice.Message.ToolCalls) != 2 || choice.Message.ToolCalls[0].Function.Name != "websearch" || choice.Message.ToolCalls[1].Function.Name != "shell" {
		t.Fatalf("sse choice = %#v calls=%+v", choice, choice.Message.ToolCalls)
	}
}

func TestOpenCodeFreeSSEOfficialCompactCallDoesNotStreamArguments(t *testing.T) {
	prefix := "我先抓取页面。\n"
	first, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta": map[string]any{"content": prefix + "webfetch {\"url\":\"https://wt"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta":         map[string]any{"content": "tr.in/Beijing\"}"},
			"finish_reason": "stop",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := "data: " + string(first) + "\n\n" + "data: " + string(second) + "\n\n" + "data: [DONE]\n\n"
	var streamed strings.Builder
	resp, err := parseSSEStreamWithReasoningToolParserCompactNames(strings.NewReader(body), func(delta string) {
		streamed.WriteString(delta)
	}, nil, parseOpenCodeFreeContentToolCalls, openCodeFreeCompactToolName)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(streamed.String(), "webfetch") || strings.Contains(streamed.String(), "wttr.in") {
		t.Fatalf("official compact call streamed to user: %q", streamed.String())
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" || len(choice.Message.ToolCalls) != 1 || choice.Message.ToolCalls[0].Function.Name != "webfetch" {
		t.Fatalf("sse choice = %#v calls=%+v", choice, choice.Message.ToolCalls)
	}
}
func TestOpenCodeFreeParenCompactHy3DoesNotStream(t *testing.T) {
	prefix := "我先抓取页面。\n"
	content := prefix + "webfetch (\"url\":\"https://wttr.in/Beijing?format=j1\")</arg_value:6124c78e>\n" +
		"<arg_key:6124c78e>timeout</arg_key:6124c78e><arg_value:6124c78e>30</arg_value:6124c78e>"
	payload, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta":         map[string]any{"content": content},
			"finish_reason": "stop",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := "data: " + string(payload) + "\n\ndata: [DONE]\n\n"
	var streamed strings.Builder
	resp, err := parseSSEStreamWithReasoningToolParserCompactNames(strings.NewReader(body), func(delta string) {
		streamed.WriteString(delta)
	}, nil, parseOpenCodeFreeContentToolCalls, openCodeFreeCompactToolName)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(streamed.String(), "webfetch") || strings.Contains(streamed.String(), "arg_key") || strings.Contains(streamed.String(), "6124c78e") {
		t.Fatalf("paren compact call streamed to user: %q", streamed.String())
	}
	if !strings.Contains(streamed.String(), "我先抓取页面") {
		t.Fatalf("preface was dropped: %q", streamed.String())
	}
	choice := resp.Choices[0]
	call := choice.Message.ToolCalls
	if choice.FinishReason != "tool_calls" || len(call) != 1 || call[0].Function.Name != "webfetch" {
		t.Fatalf("sse choice = %#v calls=%+v", choice, call)
	}
	if !strings.Contains(call[0].Function.Arguments, `"url":"https://wttr.in/Beijing?format=j1"`) || !strings.Contains(call[0].Function.Arguments, `"timeout":30`) {
		t.Fatalf("arguments = %s", call[0].Function.Arguments)
	}
	if strings.TrimSpace(choice.Message.Content) != "" {
		t.Fatalf("tool-call content = %q", choice.Message.Content)
	}
}

func TestOpenCodeFreeMixedCompactDialectsKeepEveryCall(t *testing.T) {
	content := "web_search {\"query\":\"北京天气\"}\nwebfetch {\"url\":\"https://wttr.in/Beijing?format=j1\"}"
	calls, malformed := parseOpenCodeFreeContentToolCalls(content)
	if malformed || len(calls) != 2 {
		t.Fatalf("calls=%#v malformed=%v", calls, malformed)
	}
	if calls[0].Function.Name != "web_search" || calls[1].Function.Name != "webfetch" {
		t.Fatalf("mixed dialect calls = %#v", calls)
	}

	reversedInput := `webfetch {"url":"https://wttr.in/Beijing?format=j1"}
web_search {"query":"北京天气"}`
	reversed, malformed := parseOpenCodeFreeContentToolCalls(reversedInput)
	if malformed || len(reversed) != 2 || reversed[0].Function.Name != "webfetch" || reversed[1].Function.Name != "web_search" {
		t.Fatalf("compact call order = %#v malformed=%v", reversed, malformed)
	}
}

func TestOpenCodeFreeMaclawCallUsesNameBridge(t *testing.T) {
	code := `return MACLAW_CALL("shell", {"command":"dir","workdir":"D:\\oc","timeout":120000}); return MACLAW_CALL("read", {"filePath":"a.txt","offset":10,"limit":20})`
	raw, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
		ID:       "call-1",
		Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
	}})
	if len(got) != 2 {
		t.Fatalf("calls = %+v", got)
	}
	shellArgs := openCodeFreeArgs(t, got[0].Function.Arguments)
	if got[0].ID != "call-1" || got[0].Function.Name != "bash" || shellArgs["working_dir"] == nil || shellArgs["workdir"] != nil || shellArgs["timeout"] != float64(240) {
		t.Fatalf("shell = %s %s", got[0].Function.Name, got[0].Function.Arguments)
	}
	readArgs := openCodeFreeArgs(t, got[1].Function.Arguments)
	if got[1].ID != "call-1#2" || got[1].Function.Name != "read_file" || readArgs["path"] == nil || readArgs["filePath"] != nil || readArgs["start_line"] != float64(10) || readArgs["lines"] != float64(20) {
		t.Fatalf("read = %s %s", got[1].Function.Name, got[1].Function.Arguments)
	}
	kept := AdaptOpenCodeFreeToolCalls([]string{"shell"}, []ToolCall{{
		Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
	}})
	keptShell := openCodeFreeArgs(t, kept[0].Function.Arguments)
	if len(kept) != 2 || kept[0].Function.Name != "shell" || keptShell["workdir"] == nil || keptShell["timeout"] != float64(120000) || kept[1].Function.Name != "read_file" {
		t.Fatalf("declared shell = %+v", kept)
	}
}

func openCodeFreeArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	return args
}

func TestOpenCodeFreeHostCallRoundTripAndReplay(t *testing.T) {
	presented, ok := presentOpenCodeFreeHostCall("goal", `{"action":"plan","understanding":"北京","steps":[{"title":"采集"}],"acceptance_criteria":["pdf"]}`)
	if !ok {
		t.Fatal("present")
	}
	got := AdaptOpenCodeFreeToolCalls(nil, []ToolCall{{
		ID:       "c1",
		Function: ToolCallFunction{Name: "execute", Arguments: presented},
	}})
	if len(got) != 1 || got[0].Function.Name != "goal" || !strings.Contains(got[0].Function.Arguments, "北京") {
		t.Fatalf("round trip %+v", got)
	}
	if _, ok := presentOpenCodeFreeHostCall("shell", `{"command":"dir"}`); ok {
		t.Fatal("shell was wrapped")
	}
	if _, ok := presentOpenCodeFreeHostCall("bash", `{"command":"dir"}`); ok {
		t.Fatal("bash was wrapped")
	}

	caller := []byte(`{"model":"hy4-flash-free","tools":[{"type":"function","function":{"name":"goal"}},{"type":"function","function":{"name":"generate_pdf"}}],"messages":[{"role":"user","content":"做计划"},{"role":"assistant","content":"","tool_calls":[{"function":{"name":"goal","arguments":"{\"action\":\"plan\",\"understanding\":\"北京\"}"}}]},{"role":"tool","content":"plan stored"}]}`)
	body, err := openCodeFreeClientBody(caller)
	if err != nil {
		t.Fatal(err)
	}
	if n := userReminderCount(t, body); n != 1 {
		t.Fatalf("reminder count = %d\n%s", n, body)
	}
	var parsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Messages) != 4 {
		t.Fatalf("messages = %+v", parsed.Messages)
	}
	userTurn := parsed.Messages[1].Content
	if !strings.HasPrefix(userTurn, "做计划") || strings.Count(userTurn, "<system-reminder>") != 1 || !strings.Contains(userTurn, `MACLAW_CALL("goal"`) {
		t.Fatalf("user = %s", userTurn)
	}
	assistant := parsed.Messages[2].Content
	if !strings.Contains(assistant, "execute") || !strings.Contains(assistant, `return MACLAW_CALL("goal"`) || strings.Contains(assistant, `\"`) || strings.HasPrefix(strings.TrimSpace(assistant), "goal") {
		t.Fatalf("assistant replay = %s", assistant)
	}
	last := parsed.Messages[3].Content
	if last != "plan stored" || strings.Contains(last, "<system-reminder>") {
		t.Fatalf("tool observation = %s", last)
	}

	note := OpenCodeFreeHostChannelNote([]string{"goal"})
	encoded, err := json.Marshal(userTurn)
	if err != nil {
		t.Fatal(err)
	}
	again := []byte(`{"model":"hy4-flash-free","tools":[{"type":"function","function":{"name":"goal"}},{"type":"function","function":{"name":"generate_pdf"}}],"messages":[{"role":"user","content":` + string(encoded) + `}]}`)
	second, err := openCodeFreeClientBody(again)
	if err != nil {
		t.Fatal(err)
	}
	if n := userReminderCount(t, second); n != 1 {
		t.Fatalf("replayed tail stacked the note (%d):\n%s", n, second)
	}
	if note == "" {
		t.Fatal("note")
	}

	// BR-20261121-1B807E2B4CDB: official execute returned a denial, and the
	// next body appended the harness reminder onto that tool observation.
	denied := []byte(`{"model":"hy4-flash-free","tools":[{"type":"function","function":{"name":"chat_task_request_input"}}],"messages":[{"role":"user","content":"扫描论文"},{"role":"assistant","content":"","tool_calls":[{"function":{"name":"execute","arguments":"{\"code\":\"const fs = require('fs');\"}"}}]},{"role":"tool","content":"Error: this execute call did not deliver a host tool. Submit one return MACLAW_CALL statement. Host tools: chat_task_request_input. Do not inspect the catalog."}]}`)
	deniedBody, err := openCodeFreeClientBody(denied)
	if err != nil {
		t.Fatal(err)
	}
	if n := userReminderCount(t, deniedBody); n != 1 {
		t.Fatalf("denied reminder count = %d\n%s", n, deniedBody)
	}
	var deniedParsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(deniedBody, &deniedParsed); err != nil {
		t.Fatal(err)
	}
	var sawTask, sawDenial bool
	for _, msg := range deniedParsed.Messages {
		if strings.Contains(msg.Content, "did not deliver a host tool") {
			sawDenial = true
			if strings.Contains(msg.Content, "<system-reminder>") || strings.Contains(msg.Content, "扫描论文") {
				t.Fatalf("reminder rode on the tool observation: %s", msg.Content)
			}
		}
		if strings.HasPrefix(msg.Content, "扫描论文") {
			sawTask = true
			if strings.Count(msg.Content, "<system-reminder>") != 1 {
				t.Fatalf("task turn = %s", msg.Content)
			}
		}
	}
	if !sawTask || !sawDenial {
		t.Fatalf("denied body = %s", deniedBody)
	}
}

func TestOpenCodeFreeGoalPhaseKeepsOneExample(t *testing.T) {
	planMessages := []map[string]string{
		{"role": "user", "content": "[系统续接][plan] 本轮只做规划"},
		{"role": "assistant", "content": "[系统续接][execute] index=9 引用不是阶段"},
	}
	// The assistant echo is not a phase change, so the phase stays plan and
	// its example carries no step index. The note rides on the latest user
	// turn of the wire body, and this body ends with an assistant message:
	// the note is on the user turn, not on the tail.
	planNote := openCodeFreeGoalNote(t, planMessages)
	if !strings.Contains(planNote, `"action":"plan"`) || strings.Contains(planNote, `"action":"step"`) || strings.Contains(planNote, `"index":9`) {
		t.Fatalf("plan note = %s", planNote)
	}
	if strings.Contains(planMessages[1]["content"], "<system-reminder>") {
		t.Fatalf("the note is wire-only, the caller's tail was rewritten: %v", planMessages)
	}
	replay := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接][plan] 本轮只做规划\n\n" + planNote},
	})
	if strings.Count(replay, "<system-reminder>") != 1 {
		t.Fatalf("plan note stacked: %s", replay)
	}

	executeNote := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接][plan] 上一轮规划"},
		{"role": "user", "content": "[系统续接][execute] 本轮只能提交步骤 4。调用 goal(action=\"step\", index=4, status=\"done\")"},
	})
	if strings.Contains(executeNote, "acceptance_criteria") || !strings.Contains(executeNote, `"index":4`) {
		t.Fatalf("execute note = %s", executeNote)
	}
	plain := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "做一份计划"},
	})
	if !strings.Contains(plain, "acceptance_criteria") || !strings.Contains(plain, `"action":"step"`) || !strings.Contains(plain, `"status":"progress"`) || strings.Contains(plain, `"status":"done"`) {
		t.Fatalf("unmarked note = %s", plain)
	}
}

func TestOpenCodeFreeGoalPhaseFollowsHostPrefix(t *testing.T) {
	carried := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接][execute] 按步骤执行 index=4"},
		{"role": "user", "content": "再查一下明天"},
	})
	if !strings.Contains(carried, "acceptance_criteria") || !strings.Contains(carried, `"index":1`) || strings.Contains(carried, `"index":4`) {
		t.Fatalf("old phase stuck: %s", carried)
	}
	quoted := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "请看这段：[系统续接][plan] 不是阶段"},
	})
	if !strings.Contains(quoted, "acceptance_criteria") || !strings.Contains(quoted, `"action":"step"`) {
		t.Fatalf("quoted marker became a phase: %s", quoted)
	}
	continueNote := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接] 继续当前目标，不要重新规划。index=2"},
	})
	if strings.Contains(continueNote, "acceptance_criteria") || !strings.Contains(continueNote, `"index":2`) || !strings.Contains(continueNote, `"status":"progress"`) {
		t.Fatalf("continue note = %s", continueNote)
	}
	untagged := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接] 先理解并分解目标\n本轮只做规划"},
	})
	if !strings.Contains(untagged, `"action":"plan"`) || strings.Contains(untagged, `"action":"step"`) {
		t.Fatalf("untagged plan note = %s", untagged)
	}
	echoed := openCodeFreeGoalNote(t, []map[string]string{
		{"role": "user", "content": "[系统续接][execute] 按步骤执行\n当前步骤：本轮只做规划\nindex=3"},
	})
	if strings.Contains(echoed, "acceptance_criteria") || !strings.Contains(echoed, `"index":3`) {
		t.Fatalf("execute tag lost to the step title: %s", echoed)
	}

	plan := `return MACLAW_CALL("goal", {"action":"plan","understanding":"北京天气","steps":[{"title":"采集"}],"acceptance_criteria":["pdf"]})`
	step := `return MACLAW_CALL("goal", {"action":"step","index":2,"status":"progress","result":"已查到预报"})`
	both := plan + "; " + step
	got := adaptOpenCodeExecute(t, "[系统续接] 继续当前目标，不要重新规划。", both)
	if len(got) != 1 || got[0].Function.Name != "goal" || !strings.Contains(got[0].Function.Arguments, "已查到预报") {
		t.Fatalf("continue turn = %+v", got)
	}
	got = adaptOpenCodeExecute(t, "[系统续接] 先理解并分解目标\n本轮只做规划", both)
	if len(got) != 1 || !strings.Contains(got[0].Function.Arguments, "北京天气") || strings.Contains(got[0].Function.Arguments, "已查到预报") {
		t.Fatalf("untagged plan turn = %+v", got)
	}
	got = adaptOpenCodeExecute(t, "[系统续接][execute] 按步骤执行\n当前步骤：本轮只做规划\nindex=3", both)
	if len(got) != 1 || !strings.Contains(got[0].Function.Arguments, "已查到预报") || strings.Contains(got[0].Function.Arguments, "北京天气") {
		t.Fatalf("echoed plan sentence = %+v", got)
	}
}

func TestOpenCodeFreeGoalPhaseAndDotsAreNotDelivery(t *testing.T) {
	plan := `return MACLAW_CALL("goal", {"action":"plan","understanding":"北京天气","steps":[{"title":"采集"}],"acceptance_criteria":["pdf"]})`
	step := `return MACLAW_CALL("goal", {"action":"step","index":1,"status":"done","result":"已写入 pdf"})`
	both := plan + "; " + step
	got := adaptOpenCodeExecute(t, "[系统续接][plan] 本轮只做规划", both)
	if len(got) != 1 || got[0].Function.Name != "goal" || strings.Contains(got[0].Function.Arguments, `"step"`) || !strings.Contains(got[0].Function.Arguments, "北京天气") {
		t.Fatalf("plan turn = %+v", got)
	}
	got = adaptOpenCodeExecute(t, "[系统续接][execute] 当前步骤 index=4", both)
	if len(got) != 1 || got[0].Function.Name != "goal" || !strings.Contains(got[0].Function.Arguments, `"step"`) || strings.Contains(got[0].Function.Arguments, "北京天气") {
		t.Fatalf("execute turn = %+v", got)
	}
	got = adaptOpenCodeExecute(t, "", both)
	if len(got) != 2 || got[0].Function.Name != "goal" || got[1].Function.Name != "goal" {
		t.Fatalf("unmarked turn = %+v", got)
	}

	dotted := `return MACLAW_CALL("goal", {"action":"plan","understanding":"...","steps":[{"title":"...","detail":"..."}],"acceptance_criteria":["..."]})`
	got = adaptOpenCodeExecute(t, "[系统续接][plan] 本轮只做规划", dotted)
	if len(got) != 1 || got[0].Function.Name != "execute" {
		t.Fatalf("dotted plan was stored: %+v", got)
	}
	ellipsis := "return MACLAW_CALL('goal', {action: 'plan', understanding: '…', steps: [{title: '采集'}], acceptance_criteria: ['pdf']})"
	got = adaptOpenCodeExecute(t, "[系统续接][plan] 本轮只做规划", ellipsis)
	if len(got) != 1 || got[0].Function.Name != "execute" {
		t.Fatalf("ellipsis plan was stored: %+v", got)
	}
	real := "return MACLAW_CALL('goal', {action: 'plan', understanding: '北京天气，生成 pdf。', steps: [{title: '采集…', detail: '查预报'}], acceptance_criteria: ['可打开的 pdf']})"
	got = adaptOpenCodeExecute(t, "[系统续接][plan] 本轮只做规划", real)
	if len(got) != 1 || got[0].Function.Name != "goal" || !strings.Contains(got[0].Function.Arguments, "采集…") {
		t.Fatalf("real ellipsis = %+v", got)
	}
	mixed := plan + `; return MACLAW_CALL("generate_pdf", {"content":"..."})`
	got = adaptOpenCodeExecute(t, "[系统续接][plan] 本轮只做规划", mixed)
	if len(got) != 1 || got[0].Function.Name != "goal" {
		t.Fatalf("dotted pdf was kept: %+v", got)
	}

	dottedArgs, err := json.Marshal(map[string]string{"code": dotted})
	if err != nil {
		t.Fatal(err)
	}
	retry := OpenCodeFreeHostChannelRetryForTurn([]string{"goal", "bash"}, "[系统续接][plan] 本轮只做规划", string(dottedArgs))
	if !strings.Contains(retry, "example dots") || !strings.Contains(retry, "goal") || strings.Contains(retry, "Do not retry") || strings.Contains(retry, "<system-reminder>") {
		t.Fatalf("dots retry = %s", retry)
	}
	stepArgs, err := json.Marshal(map[string]string{"code": step})
	if err != nil {
		t.Fatal(err)
	}
	retry = OpenCodeFreeHostChannelRetryForTurn([]string{"goal"}, "[系统续接][plan] 本轮只做规划", string(stepArgs))
	if !strings.Contains(retry, "action plan") || strings.Contains(retry, "action step") || strings.Contains(retry, "example dots") {
		t.Fatalf("phase retry = %s", retry)
	}
	planArgs, err := json.Marshal(map[string]string{"code": plan})
	if err != nil {
		t.Fatal(err)
	}
	retry = OpenCodeFreeHostChannelRetryForTurn([]string{"goal"}, "[系统续接][execute] index=4", string(planArgs))
	if !strings.Contains(retry, "action step") || strings.Contains(retry, "action plan") {
		t.Fatalf("execute retry = %s", retry)
	}
	retry = OpenCodeFreeHostChannelRetryForTurn([]string{"goal"}, "[系统续接][plan] 本轮只做规划", `{"code":"return Object.keys(tools||{})"}`)
	if !strings.Contains(retry, "did not deliver") || strings.Contains(retry, "example dots") {
		t.Fatalf("catalog retry = %s", retry)
	}
}

func openCodeFreeGoalNote(t *testing.T, messages []map[string]string) string {
	t.Helper()
	caller, err := json.Marshal(map[string]any{
		"model":    "hy4-flash-free",
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "goal"}}},
		"messages": messages,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := openCodeFreeClientBody(caller)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	// The note rides on the latest user turn of the wire body, and the body
	// does not always end with a user message: an assistant tail, or an
	// echoed step, stays behind it. Read the note back from the message that
	// carries it instead of assuming it is last, otherwise a test with an
	// assistant tail fails on the tail rather than on the note.
	last := ""
	for i := len(parsed.Messages) - 1; i >= 0; i-- {
		if strings.Contains(parsed.Messages[i].Content, "<system-reminder>") {
			last = parsed.Messages[i].Content
			break
		}
	}
	if last == "" {
		last = parsed.Messages[len(parsed.Messages)-1].Content
		t.Fatalf("note missing: %s", last)
	}
	at := strings.LastIndex(last, "<system-reminder>")
	if at < 0 {
		t.Fatalf("note missing: %s", last)
	}
	return last
}

func adaptOpenCodeExecute(t *testing.T, userText, code string) []ToolCall {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	return AdaptOpenCodeFreeToolCallsForTurn(userText, nil, []ToolCall{{
		ID:       "call-1",
		Function: ToolCallFunction{Name: "execute", Arguments: string(raw)},
	}})
}

func userReminderCount(t *testing.T, body []byte) int {
	t.Helper()
	var parsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, msg := range parsed.Messages {
		if msg.Role != "system" {
			n += strings.Count(msg.Content, "<system-reminder>")
		}
	}
	return n
}

// The diagnostic replay is the sentence openCodeFreeConversation writes for a
// host extra. The model copied it, including a trailing tag, and the turn
// stopped. Reading it back is the same execute delivery the channel already
// runs, so the retrieval gate sees memory_recall.
func TestOpenCodeFreeHostReplayBecomesMemoryRecall(t *testing.T) {
	const leaked = "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\n</rfl:parameter>"
	msg := &Message{Role: "assistant", Content: leaked}
	finish, changed := adoptLeakedToolCallsWithParser(msg, msg.Content, parseOpenCodeFreeContentToolCalls)
	if !changed || finish != "tool_calls" || msg.Content != "" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "execute" {
		t.Fatalf("adopt finish=%q changed=%v content=%q calls=%+v", finish, changed, msg.Content, msg.ToolCalls)
	}
	presented := PresentOpenCodeFreeMessage([]string{"memory_recall", "knowledge_search", "web_search"}, *msg)
	if presented.Content != "" || len(presented.ToolCalls) != 1 || presented.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("presented = content=%q calls=%+v", presented.Content, presented.ToolCalls)
	}
	if got := openCodeFreeArgs(t, presented.ToolCalls[0].Function.Arguments)["query"]; got != "查看 dgx spark服务器状态" {
		t.Fatalf("query = %#v", got)
	}

	withoutTag := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	again := PresentOpenCodeFreeMessage([]string{"memory_recall"}, mustAdoptOpenCodeFreeReplay(t, withoutTag))
	if len(again.ToolCalls) != 1 || again.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("untagged = %+v", again.ToolCalls)
	}

	joined := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\nexecute return MACLAW_CALL(\"knowledge_search\", {\"query\":\"dgx\"})"
	both := PresentOpenCodeFreeMessage([]string{"memory_recall", "knowledge_search"}, mustAdoptOpenCodeFreeReplay(t, joined))
	if len(both.ToolCalls) != 2 || both.ToolCalls[0].Function.Name != "memory_recall" || both.ToolCalls[1].Function.Name != "knowledge_search" {
		t.Fatalf("joined replay = %+v", both.ToolCalls)
	}

	toolsForm := "tools.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	fromTools := PresentOpenCodeFreeMessage([]string{"memory_recall"}, mustAdoptOpenCodeFreeReplay(t, toolsForm))
	if len(fromTools.ToolCalls) != 1 || fromTools.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("tools form = %+v", fromTools.ToolCalls)
	}

	partialTag := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})\n</rfl"
	partial := PresentOpenCodeFreeMessage([]string{"memory_recall"}, mustAdoptOpenCodeFreeReplay(t, partialTag))
	if len(partial.ToolCalls) != 1 || partial.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("partial tag = %+v", partial.ToolCalls)
	}
	if got := openCodeFreeArgs(t, partial.ToolCalls[0].Function.Arguments)["query"]; got != "天气" {
		t.Fatalf("partial tag query = %#v", got)
	}
}

// The Hub fast route renders memory_recall as a real tool. The same replay
// the free channel wraps as execute has to become that call here, and the
// sentence must not reach the chat.
func TestSharedHostReplayBecomesMemoryRecall(t *testing.T) {
	const leaked = "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\n</rfl:parameter>"
	calls, malformed := ParseContentToolCallsDetailed(leaked)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("parse calls=%+v malformed=%v", calls, malformed)
	}
	if got := openCodeFreeArgs(t, calls[0].Function.Arguments)["query"]; got != "查看 dgx spark服务器状态" {
		t.Fatalf("query = %#v", got)
	}

	msg := &Message{Role: "assistant", Content: leaked}
	finish, changed := adoptLeakedToolCalls(msg, msg.Content)
	if !changed || finish != "tool_calls" || msg.Content != "" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("adopt finish=%q changed=%v content=%q calls=%+v", finish, changed, msg.Content, msg.ToolCalls)
	}

	withoutTag := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(withoutTag)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("untagged calls=%+v malformed=%v", calls, malformed)
	}

	toolsForm := "tools.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(toolsForm)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("tools form calls=%+v malformed=%v", calls, malformed)
	}
	if got := openCodeFreeArgs(t, calls[0].Function.Arguments)["query"]; got != "查看 dgx spark服务器状态" {
		t.Fatalf("tools query = %#v", got)
	}
	bracket := "tools[\"memory_recall\"]({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(bracket)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("bracket form calls=%+v malformed=%v", calls, malformed)
	}
	spaced := "tools .memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(spaced)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("spaced tools form calls=%+v malformed=%v", calls, malformed)
	}
	optional := "tools?.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(optional)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("optional tools form calls=%+v malformed=%v", calls, malformed)
	}
	spacedOptional := "tools ?.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(spacedOptional)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("spaced optional tools form calls=%+v malformed=%v", calls, malformed)
	}
	newlineTools := "tools\n.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(newlineTools)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("newline tools form calls=%+v malformed=%v", calls, malformed)
	}
	bare := "MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(bare)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("bare call calls=%+v malformed=%v", calls, malformed)
	}
	returned := "return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(returned)
	if malformed || len(calls) != 1 || calls[0].Function.Name != "memory_recall" {
		t.Fatalf("return call calls=%+v malformed=%v", calls, malformed)
	}
	toolsSentence := "The tools return a list of files."
	calls, malformed = ParseContentToolCallsDetailed(toolsSentence)
	if malformed || len(calls) != 0 {
		t.Fatalf("ordinary tools sentence calls=%+v malformed=%v", calls, malformed)
	}
	toolsVisible, toolsHold, toolsSuppress := HoldContentToolCallStream(toolsSentence, false)
	if toolsSuppress || toolsHold != "" || toolsVisible != toolsSentence {
		t.Fatalf("ordinary tools sentence visible=%q hold=%q suppress=%v", toolsVisible, toolsHold, toolsSuppress)
	}
	toolsPeriod := "The tools. They return a list of files."
	calls, malformed = ParseContentToolCallsDetailed(toolsPeriod)
	if malformed || len(calls) != 0 {
		t.Fatalf("tools period sentence calls=%+v malformed=%v", calls, malformed)
	}
	gluedTools := "toolbox.memory_recall({\"query\":\"天气\"})"
	calls, malformed = ParseContentToolCallsDetailed(gluedTools)
	if malformed || len(calls) != 0 {
		t.Fatalf("glued tools calls=%+v malformed=%v", calls, malformed)
	}
	toolsCutoff := "tools.memory_recall({\"query\":\"x\""
	calls, malformed = ParseContentToolCallsDetailed(toolsCutoff)
	if len(calls) != 0 || !malformed {
		t.Fatalf("tools cutoff calls=%#v malformed=%v", calls, malformed)
	}

	joined := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\nexecute return MACLAW_CALL(\"knowledge_search\", {\"query\":\"dgx\"})"
	calls, malformed = ParseContentToolCallsDetailed(joined)
	if malformed || len(calls) != 2 || calls[0].Function.Name != "memory_recall" || calls[1].Function.Name != "knowledge_search" {
		t.Fatalf("joined calls=%+v malformed=%v", calls, malformed)
	}

	prose := "请使用 return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) 这种形式。"
	calls, malformed = ParseContentToolCallsDetailed(prose)
	if malformed || len(calls) != 0 {
		t.Fatalf("prose calls=%+v malformed=%v", calls, malformed)
	}
	preface := "我先看一下。\nexecute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = ParseContentToolCallsDetailed(preface)
	if malformed || len(calls) != 0 {
		t.Fatalf("preface calls=%+v malformed=%v", calls, malformed)
	}
	dots := "return MACLAW_CALL(\"goal\", {\"understanding\":\"...\"})"
	calls, malformed = ParseContentToolCallsDetailed(dots)
	if malformed || len(calls) != 0 {
		t.Fatalf("dotted example calls=%+v malformed=%v", calls, malformed)
	}

	cutoff := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"x\""
	calls, malformed = ParseContentToolCallsDetailed(cutoff)
	if len(calls) != 0 || !malformed {
		t.Fatalf("cutoff calls=%#v malformed=%v", calls, malformed)
	}

	streamed, streamMsg, streamFinish := sharedStreamedReplay(t, leaked)
	if streamed != "" || streamFinish != "tool_calls" || streamMsg.Content != "" || len(streamMsg.ToolCalls) != 1 || streamMsg.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("sse stream=%q finish=%q content=%q calls=%+v", streamed, streamFinish, streamMsg.Content, streamMsg.ToolCalls)
	}
	if got := openCodeFreeArgs(t, streamMsg.ToolCalls[0].Function.Arguments)["query"]; got != "查看 dgx spark服务器状态" {
		t.Fatalf("sse query = %#v", got)
	}

	chunked, chunkMsg, chunkFinish := sharedStreamedReplay(t, "execute return ", "MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\n</rfl:parameter>")
	if chunked != "" || chunkFinish != "tool_calls" || chunkMsg.Content != "" || len(chunkMsg.ToolCalls) != 1 || chunkMsg.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("chunked stream=%q finish=%q content=%q calls=%+v", chunked, chunkFinish, chunkMsg.Content, chunkMsg.ToolCalls)
	}

	shown, prefaceMsg, prefaceFinish := sharedStreamedReplay(t, "我先看一下。\n", "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if prefaceFinish != "stop" || len(prefaceMsg.ToolCalls) != 0 || !strings.Contains(shown, "我先看一下") || !strings.Contains(shown, "MACLAW_CALL") {
		t.Fatalf("preface stream=%q finish=%q content=%q calls=%+v", shown, prefaceFinish, prefaceMsg.Content, prefaceMsg.ToolCalls)
	}

	plan, planMsg, planFinish := sharedStreamedReplay(t, "execute", " the plan")
	if planFinish != "stop" || plan != "execute the plan" || planMsg.Content != "execute the plan" || len(planMsg.ToolCalls) != 0 {
		t.Fatalf("execute sentence stream=%q finish=%q content=%q calls=%+v", plan, planFinish, planMsg.Content, planMsg.ToolCalls)
	}
	ordinary := "please return the file"
	visible, hold, suppress := HoldContentToolCallStream(ordinary, false)
	if suppress || hold != "" || visible != ordinary {
		t.Fatalf("ordinary return visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	marked := "note <tool_call>\nexecute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})"
	visible, hold, suppress = HoldContentToolCallStream(marked, false)
	if strings.Contains(visible, "tool_call") || strings.Contains(visible, "MACLAW_CALL") || hold != "" || !suppress {
		t.Fatalf("marker before replay visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	if visible != "note " {
		t.Fatalf("marker prefix visible=%q", visible)
	}
}

func sharedStreamedReplay(t *testing.T, chunks ...string) (string, Message, string) {
	t.Helper()
	events := make([]map[string]any, 0, len(chunks))
	for i, chunk := range chunks {
		event := map[string]any{"delta": map[string]any{"content": chunk}}
		if i == len(chunks)-1 {
			event["finish_reason"] = "stop"
		}
		events = append(events, event)
	}
	var streamed strings.Builder
	resp, err := parseSSEStream(strings.NewReader(openCodeFreeSSEBody(t, events...)), func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatal("empty sse response")
	}
	choice := resp.Choices[0]
	return streamed.String(), choice.Message, choice.FinishReason
}

func mustAdoptOpenCodeFreeReplay(t *testing.T, content string) Message {
	t.Helper()
	msg := &Message{Role: "assistant", Content: content}
	finish, changed := adoptLeakedToolCallsWithParser(msg, msg.Content, parseOpenCodeFreeContentToolCalls)
	if !changed || finish != "tool_calls" || msg.Content != "" {
		t.Fatalf("adopt %q finish=%q changed=%v content=%q calls=%+v", content, finish, changed, msg.Content, msg.ToolCalls)
	}
	return *msg
}

func TestOpenCodeFreeHostReplayMentionStaysText(t *testing.T) {
	prose := "请使用 return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) 这种形式。"
	calls, malformed := parseOpenCodeFreeContentToolCalls(prose)
	if malformed || len(calls) != 0 {
		t.Fatalf("prose mention calls=%#v malformed=%v", calls, malformed)
	}
	withAnswer := "我先看一下。\nexecute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})"
	calls, malformed = parseOpenCodeFreeContentToolCalls(withAnswer)
	if malformed || len(calls) != 0 {
		t.Fatalf("answer plus replay calls=%#v malformed=%v", calls, malformed)
	}
	quoted := "const example = \"return MACLAW_CALL(\\\"memory_recall\\\", {\\\"query\\\":\\\"天气\\\"})\""
	calls, malformed = parseOpenCodeFreeContentToolCalls(quoted)
	if malformed || len(calls) != 0 {
		t.Fatalf("quoted example calls=%#v malformed=%v", calls, malformed)
	}
	glued := "executereturn MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})"
	calls, malformed = parseOpenCodeFreeContentToolCalls(glued)
	if malformed || len(calls) != 0 {
		t.Fatalf("glued word calls=%#v malformed=%v", calls, malformed)
	}
	dots := "return MACLAW_CALL(\"goal\", {\"understanding\":\"...\"})"
	calls, malformed = parseOpenCodeFreeContentToolCalls(dots)
	if malformed || len(calls) != 0 {
		t.Fatalf("dotted example calls=%#v malformed=%v", calls, malformed)
	}
	returns := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) returns the saved value"
	calls, malformed = parseOpenCodeFreeContentToolCalls(returns)
	if malformed || len(calls) != 0 {
		t.Fatalf("returns sentence calls=%#v malformed=%v", calls, malformed)
	}
	genericCalls, genericMalformed := ParseContentToolCallsDetailed(prose)
	if genericMalformed || len(genericCalls) != 0 {
		t.Fatalf("generic parser adopted a host replay: %#v %v", genericCalls, genericMalformed)
	}
}

func TestOpenCodeFreeBrokenHostReplayIsMalformed(t *testing.T) {
	cutoff := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"x\""
	calls, malformed := parseOpenCodeFreeContentToolCalls(cutoff)
	if len(calls) != 0 || !malformed {
		t.Fatalf("cutoff calls=%#v malformed=%v", calls, malformed)
	}
	msg := &Message{Content: cutoff}
	finish, changed := adoptLeakedToolCallsWithParser(msg, msg.Content, parseOpenCodeFreeContentToolCalls)
	if !changed || finish != "stop" || msg.Content != MalformedContentToolCallErrorMsg {
		t.Fatalf("malformed adopt finish=%q changed=%v content=%q", finish, changed, msg.Content)
	}
	mentioned := "请使用 execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"x\""
	calls, malformed = parseOpenCodeFreeContentToolCalls(mentioned)
	if malformed || len(calls) != 0 {
		t.Fatalf("cutoff inside a sentence calls=%#v malformed=%v", calls, malformed)
	}
	// A quote that runs onto the next line is the answer continuing.
	continued := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看\n然后说明状态。"
	calls, malformed = parseOpenCodeFreeContentToolCalls(continued)
	if malformed || len(calls) != 0 {
		t.Fatalf("newline cutoff calls=%#v malformed=%v", calls, malformed)
	}
	toolsCutoff := "tools.memory_recall({\"query\":\"x\""
	calls, malformed = parseOpenCodeFreeContentToolCalls(toolsCutoff)
	if len(calls) != 0 || !malformed {
		t.Fatalf("tools cutoff calls=%#v malformed=%v", calls, malformed)
	}
	toolsMention := "请使用 tools.memory_recall({\"query\":\"x\""
	calls, malformed = parseOpenCodeFreeContentToolCalls(toolsMention)
	if malformed || len(calls) != 0 {
		t.Fatalf("tools cutoff inside a sentence calls=%#v malformed=%v", calls, malformed)
	}
	official := "tools.shell({\"command\":\"ls\""
	calls, malformed = parseOpenCodeFreeContentToolCalls(official)
	if malformed || len(calls) != 0 {
		t.Fatalf("official tools cutoff calls=%#v malformed=%v", calls, malformed)
	}
}

func TestOpenCodeFreeHostReplayDoesNotStream(t *testing.T) {
	const leaked = "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\n</rfl:parameter>"
	streamed, msg, finish := openCodeFreeStreamedReplay(t, leaked)
	if streamed != "" {
		t.Fatalf("replay streamed: %q", streamed)
	}
	if finish != "tool_calls" || msg.Content != "" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "execute" {
		t.Fatalf("sse finish=%q content=%q calls=%+v", finish, msg.Content, msg.ToolCalls)
	}
	presented := PresentOpenCodeFreeMessage([]string{"memory_recall"}, msg)
	if len(presented.ToolCalls) != 1 || presented.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("sse presented = %+v", presented.ToolCalls)
	}
	if args := openCodeFreeArgs(t, presented.ToolCalls[0].Function.Arguments)["query"]; args != "查看 dgx spark服务器状态" {
		t.Fatalf("sse query = %#v", args)
	}

	chunked, chunkMsg, chunkFinish := openCodeFreeStreamedReplay(t, "execute return ", "MACLAW_CALL(\"memory_recall\", {\"query\":\"查看 dgx spark服务器状态\"})\n</rfl:parameter>")
	if chunked != "" || chunkFinish != "tool_calls" || chunkMsg.Content != "" || len(chunkMsg.ToolCalls) != 1 {
		t.Fatalf("chunked stream=%q finish=%q content=%q calls=%+v", chunked, chunkFinish, chunkMsg.Content, chunkMsg.ToolCalls)
	}

	prose := "请使用 return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) 这种形式。"
	shown, proseMsg, proseFinish := openCodeFreeStreamedReplay(t, prose)
	if proseFinish != "stop" || proseMsg.Content != prose || len(proseMsg.ToolCalls) != 0 || shown != prose {
		t.Fatalf("prose stream=%q finish=%q content=%q calls=%+v", shown, proseFinish, proseMsg.Content, proseMsg.ToolCalls)
	}

	cutoff := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"x\""
	cutoffStream, cutoffMsg, cutoffFinish := openCodeFreeStreamedReplay(t, cutoff)
	if strings.Contains(cutoffStream, "MACLAW_CALL") || strings.Contains(cutoffStream, "query") {
		t.Fatalf("cutoff streamed: %q", cutoffStream)
	}
	if cutoffFinish != "stop" || cutoffMsg.Content != MalformedContentToolCallErrorMsg || len(cutoffMsg.ToolCalls) != 0 {
		t.Fatalf("cutoff sse finish=%q content=%q calls=%+v", cutoffFinish, cutoffMsg.Content, cutoffMsg.ToolCalls)
	}

	ordinary := "please return the file"
	visible, hold, suppress := holdContentToolCallStreamMatching(ordinary, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != ordinary {
		t.Fatalf("ordinary return visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	pleaseReturn := "please return"
	visible, hold, suppress = holdContentToolCallStreamMatching(pleaseReturn, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != pleaseReturn {
		t.Fatalf("please return visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	noteTail := "note execute return"
	visible, hold, suppress = holdContentToolCallStreamMatching(noteTail, false, openCodeFreeCompactToolName, false)
	if suppress || visible != "note " || hold != "execute return" {
		t.Fatalf("execute return tail visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = holdContentToolCallStreamMatching(noteTail, true, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != noteTail {
		t.Fatalf("execute return tail flush visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	openQuote := "say \"execute return"
	visible, hold, suppress = holdContentToolCallStreamMatching(openQuote, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != openQuote {
		t.Fatalf("quoted execute return visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	bare := "execute"
	visible, hold, suppress = holdContentToolCallStreamMatching(bare, true, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != bare {
		t.Fatalf("bare execute visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	mac := "MAC address is aa:bb"
	visible, hold, suppress = holdContentToolCallStreamMatching(mac, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != mac {
		t.Fatalf("MAC address visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	serverMAC := "The server MAC"
	visible, hold, suppress = holdContentToolCallStreamMatching(serverMAC, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != serverMAC {
		t.Fatalf("server MAC visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	letter := "M"
	visible, hold, suppress = holdContentToolCallStreamMatching(letter, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != letter {
		t.Fatalf("letter M visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	two := "MA"
	visible, hold, suppress = holdContentToolCallStreamMatching(two, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != two {
		t.Fatalf("letter MA visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	planM := "Plan M"
	visible, hold, suppress = holdContentToolCallStreamMatching(planM, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != planM {
		t.Fatalf("plan M visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	quotedMACLAW := "note \"MACLAW\""
	visible, hold, suppress = holdContentToolCallStreamMatching(quotedMACLAW, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != quotedMACLAW {
		t.Fatalf("quoted MACLAW visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	execMVis, execMHold, execMSuppress, execMOK := openCodeFreeHostReplayStreamHold("execute M", false, false)
	if !execMOK || execMSuppress || execMVis != "" || execMHold != "execute M" {
		t.Fatalf("execute M visible=%q hold=%q suppress=%v ok=%v", execMVis, execMHold, execMSuppress, execMOK)
	}
	tagMVis, tagMHold, tagMSuppress, tagMOK := openCodeFreeHostReplayStreamHold("</tools> M", false, false)
	if !tagMOK || tagMSuppress || tagMVis != "" || tagMHold != "</tools> M" {
		t.Fatalf("tag M visible=%q hold=%q suppress=%v ok=%v", tagMVis, tagMHold, tagMSuppress, tagMOK)
	}
	serverMACLAW := "The server MACLAW"
	visible, hold, suppress = holdContentToolCallStreamMatching(serverMACLAW, false, openCodeFreeCompactToolName, false)
	if suppress || visible != "The server " || hold != "MACLAW" {
		t.Fatalf("server MACLAW visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	visible, hold, suppress = holdContentToolCallStreamMatching(serverMACLAW, true, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != serverMACLAW {
		t.Fatalf("server MACLAW flush visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	shortTail := "execute return MACLA"
	shortVis, shortHold, shortSuppress, shortOK := openCodeFreeHostReplayStreamHold(shortTail, false, false)
	if !shortOK || shortSuppress || shortVis != "" || shortHold != shortTail {
		t.Fatalf("short MAC tail visible=%q hold=%q suppress=%v ok=%v", shortVis, shortHold, shortSuppress, shortOK)
	}
	tokenHeadVis, tokenHead, tokenHeadSuppress, tokenHeadOK := openCodeFreeHostReplayStreamHold("MAC", false, false)
	if !tokenHeadOK || tokenHeadSuppress || tokenHeadVis != "" || tokenHead != "MAC" {
		t.Fatalf("token head visible=%q hold=%q suppress=%v ok=%v", tokenHeadVis, tokenHead, tokenHeadSuppress, tokenHeadOK)
	}
	execHeadVis, execHead, execHeadSuppress, execHeadOK := openCodeFreeHostReplayStreamHold("execute", false, false)
	if !execHeadOK || execHeadSuppress || execHeadVis != "" || execHead != "execute" {
		t.Fatalf("execute head visible=%q hold=%q suppress=%v ok=%v", execHeadVis, execHead, execHeadSuppress, execHeadOK)
	}
	pleaseExec := "please execute"
	visible, hold, suppress = holdContentToolCallStreamMatching(pleaseExec, false, openCodeFreeCompactToolName, false)
	if suppress || hold != "" || visible != pleaseExec {
		t.Fatalf("please execute visible=%q hold=%q suppress=%v", visible, hold, suppress)
	}
	genericVisible, genericHold, genericSuppress := HoldContentToolCallStream(leaked, true)
	if !genericSuppress || genericHold != "" || genericVisible != "" {
		t.Fatalf("generic stream showed the replay: visible=%q hold=%q suppress=%v", genericVisible, genericHold, genericSuppress)
	}

	proseMention := "请使用 return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) 这种形式。"
	if _, _, _, ok := openCodeFreeHostReplayStreamHold(proseMention, false, false); ok {
		t.Fatal("finished mention was held")
	}
	heldVis, held, heldSuppress, heldOK := openCodeFreeHostReplayStreamHold(leaked, false, false)
	if !heldOK || heldSuppress || heldVis != "" || held != leaked {
		t.Fatalf("pure replay hold visible=%q hold=%q suppress=%v ok=%v", heldVis, held, heldSuppress, heldOK)
	}

	preface, prefaceMsg, prefaceFinish := openCodeFreeStreamedReplay(t, "我先看一下。\n", "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if prefaceFinish != "stop" || len(prefaceMsg.ToolCalls) != 0 || prefaceMsg.Content == "" {
		t.Fatalf("preface finish=%q content=%q calls=%+v", prefaceFinish, prefaceMsg.Content, prefaceMsg.ToolCalls)
	}
	if !strings.Contains(preface, "我先看一下") || !strings.Contains(preface, "MACLAW_CALL") {
		t.Fatalf("preface stream=%q", preface)
	}
	var live strings.Builder
	liveFilter := newContentToolCallDeltaFilterWithCompactNames(func(delta string) { live.WriteString(delta) }, openCodeFreeCompactToolName)
	liveFilter.Write("我先看一下。\n")
	liveFilter.Write("execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if !strings.Contains(live.String(), "我先看一下") || !strings.Contains(live.String(), "MACLAW_CALL") {
		t.Fatalf("call after prose stayed buffered: %q", live.String())
	}

	toolsForm := "tools.memory_recall({\"query\":\"查看 dgx spark服务器状态\"})"
	toolsStream, toolsMsg, toolsFinish := openCodeFreeStreamedReplay(t, toolsForm)
	if toolsStream != "" || toolsFinish != "tool_calls" || toolsMsg.Content != "" || len(toolsMsg.ToolCalls) != 1 {
		t.Fatalf("tools stream=%q finish=%q content=%q calls=%+v", toolsStream, toolsFinish, toolsMsg.Content, toolsMsg.ToolCalls)
	}
	toolsPresented := PresentOpenCodeFreeMessage([]string{"memory_recall"}, toolsMsg)
	if len(toolsPresented.ToolCalls) != 1 || toolsPresented.ToolCalls[0].Function.Name != "memory_recall" {
		t.Fatalf("tools presented = %+v", toolsPresented.ToolCalls)
	}
	if args := openCodeFreeArgs(t, toolsPresented.ToolCalls[0].Function.Arguments)["query"]; args != "查看 dgx spark服务器状态" {
		t.Fatalf("tools query = %#v", args)
	}

	splitExec, splitMsg, splitFinish := openCodeFreeStreamedReplay(t, "execute", " return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if splitExec != "" || splitFinish != "tool_calls" || splitMsg.Content != "" || len(splitMsg.ToolCalls) != 1 {
		t.Fatalf("split execute stream=%q finish=%q content=%q calls=%+v", splitExec, splitFinish, splitMsg.Content, splitMsg.ToolCalls)
	}
	sentence, sentenceMsg, sentenceFinish := openCodeFreeStreamedReplay(t, "execute", " the plan")
	if sentenceFinish != "stop" || sentence != "execute the plan" || sentenceMsg.Content != "execute the plan" || len(sentenceMsg.ToolCalls) != 0 {
		t.Fatalf("execute sentence stream=%q finish=%q content=%q calls=%+v", sentence, sentenceFinish, sentenceMsg.Content, sentenceMsg.ToolCalls)
	}
	tagged, taggedMsg, taggedFinish := openCodeFreeStreamedReplay(t, "</rfl:parameter>\n", "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if tagged != "" || taggedFinish != "tool_calls" || taggedMsg.Content != "" || len(taggedMsg.ToolCalls) != 1 {
		t.Fatalf("tag split stream=%q finish=%q content=%q calls=%+v", tagged, taggedFinish, taggedMsg.Content, taggedMsg.ToolCalls)
	}
	lines, linesMsg, linesFinish := openCodeFreeStreamedReplay(t, "第一句。", "\n", "第二句。")
	if linesFinish != "stop" || lines != "第一句。\n第二句。" || linesMsg.Content != lines || len(linesMsg.ToolCalls) != 0 {
		t.Fatalf("newline stream=%q finish=%q content=%q calls=%+v", lines, linesFinish, linesMsg.Content, linesMsg.ToolCalls)
	}
	toolsSplit, toolsSplitMsg, toolsSplitFinish := openCodeFreeStreamedReplay(t, "tools.memory_recall", "({\"query\":\"天气\"})")
	if toolsSplit != "" || toolsSplitFinish != "tool_calls" || toolsSplitMsg.Content != "" || len(toolsSplitMsg.ToolCalls) != 1 {
		t.Fatalf("tools split stream=%q finish=%q content=%q calls=%+v", toolsSplit, toolsSplitFinish, toolsSplitMsg.Content, toolsSplitMsg.ToolCalls)
	}

	partialTag := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})\n</rfl"
	partialVis, partialHold, partialSuppress, partialOK := openCodeFreeHostReplayStreamHold(partialTag, false, false)
	if !partialOK || partialSuppress || partialVis != "" || partialHold != partialTag {
		t.Fatalf("partial tag hold visible=%q hold=%q suppress=%v ok=%v", partialVis, partialHold, partialSuppress, partialOK)
	}
	partialStream, partialMsg, partialFinish := openCodeFreeStreamedReplay(t, partialTag)
	if partialStream != "" || partialFinish != "tool_calls" || partialMsg.Content != "" || len(partialMsg.ToolCalls) != 1 {
		t.Fatalf("partial tag stream=%q finish=%q content=%q calls=%+v", partialStream, partialFinish, partialMsg.Content, partialMsg.ToolCalls)
	}
	splitTag, splitTagMsg, splitTagFinish := openCodeFreeStreamedReplay(t, "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})\n<", "/rfl:parameter>")
	if splitTag != "" || splitTagFinish != "tool_calls" || splitTagMsg.Content != "" || len(splitTagMsg.ToolCalls) != 1 {
		t.Fatalf("split tag stream=%q finish=%q content=%q calls=%+v", splitTag, splitTagFinish, splitTagMsg.Content, splitTagMsg.ToolCalls)
	}
	leadTag, leadTagMsg, leadTagFinish := openCodeFreeStreamedReplay(t, "<", "/rfl:parameter>\nexecute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"})")
	if leadTag != "" || leadTagFinish != "tool_calls" || leadTagMsg.Content != "" || len(leadTagMsg.ToolCalls) != 1 {
		t.Fatalf("leading tag stream=%q finish=%q content=%q calls=%+v", leadTag, leadTagFinish, leadTagMsg.Content, leadTagMsg.ToolCalls)
	}
	unfinishedTools := "execute return tools.memory_recall"
	unfinishedVis, unfinishedHold, unfinishedSuppress, unfinishedOK := openCodeFreeHostReplayStreamHold(unfinishedTools, false, false)
	if !unfinishedOK || unfinishedSuppress || unfinishedVis != "" || unfinishedHold != unfinishedTools {
		t.Fatalf("unfinished tools head visible=%q hold=%q suppress=%v ok=%v", unfinishedVis, unfinishedHold, unfinishedSuppress, unfinishedOK)
	}
	taggedTools := "<tools> execute return tools.memory_recall"
	taggedVis, taggedHold, taggedSuppress, taggedOK := openCodeFreeHostReplayStreamHold(taggedTools, false, false)
	if !taggedOK || taggedSuppress || taggedVis != "" || taggedHold != taggedTools {
		t.Fatalf("tagged unfinished tools visible=%q hold=%q suppress=%v ok=%v", taggedVis, taggedHold, taggedSuppress, taggedOK)
	}
	word, wordMsg, wordFinish := openCodeFreeStreamedReplay(t, "ex", "ample")
	if wordFinish != "stop" || word != "example" || wordMsg.Content != "example" || len(wordMsg.ToolCalls) != 0 {
		t.Fatalf("word prefix stream=%q finish=%q content=%q calls=%+v", word, wordFinish, wordMsg.Content, wordMsg.ToolCalls)
	}
	loneMark, loneMarkMsg, loneMarkFinish := openCodeFreeStreamedReplay(t, "<")
	if loneMarkFinish != "stop" || loneMark != "<" || loneMarkMsg.Content != "<" || len(loneMarkMsg.ToolCalls) != 0 {
		t.Fatalf("lone mark stream=%q finish=%q content=%q calls=%+v", loneMark, loneMarkFinish, loneMarkMsg.Content, loneMarkMsg.ToolCalls)
	}
	returns := "execute return MACLAW_CALL(\"memory_recall\", {\"query\":\"天气\"}) returns the saved value"
	if _, _, _, ok := openCodeFreeHostReplayStreamHold(returns, false, false); ok {
		t.Fatal("finished word after a call was held")
	}
	toolsCutoff := "tools.memory_recall({\"query\":\"x\""
	toolsCutoffStream, toolsCutoffMsg, toolsCutoffFinish := openCodeFreeStreamedReplay(t, toolsCutoff)
	if strings.Contains(toolsCutoffStream, "memory_recall") || strings.Contains(toolsCutoffStream, "query") {
		t.Fatalf("tools cutoff streamed: %q", toolsCutoffStream)
	}
	if toolsCutoffFinish != "stop" || toolsCutoffMsg.Content != MalformedContentToolCallErrorMsg || len(toolsCutoffMsg.ToolCalls) != 0 {
		t.Fatalf("tools cutoff sse finish=%q content=%q calls=%+v", toolsCutoffFinish, toolsCutoffMsg.Content, toolsCutoffMsg.ToolCalls)
	}
}

func openCodeFreeStreamedReplay(t *testing.T, chunks ...string) (string, Message, string) {
	t.Helper()
	events := make([]map[string]any, 0, len(chunks))
	for i, chunk := range chunks {
		event := map[string]any{"delta": map[string]any{"content": chunk}}
		if i == len(chunks)-1 {
			event["finish_reason"] = "stop"
		}
		events = append(events, event)
	}
	var streamed strings.Builder
	resp, err := parseSSEStreamWithReasoningToolParserCompactNames(strings.NewReader(openCodeFreeSSEBody(t, events...)), func(delta string) {
		streamed.WriteString(delta)
	}, nil, parseOpenCodeFreeContentToolCalls, openCodeFreeCompactToolName)
	if err != nil {
		t.Fatal(err)
	}
	choice := resp.Choices[0]
	return streamed.String(), choice.Message, choice.FinishReason
}
