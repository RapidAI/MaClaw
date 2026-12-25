package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func writeFakeExecutable(t *testing.T, dir, base string) string {
	t.Helper()
	name := base
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("fake"), 0o755); err != nil {
		t.Fatalf("write fake executable %s: %v", p, err)
	}
	return p
}

func TestACPLLMProviderNormalizationAndIdentity(t *testing.T) {
	p := normalizeMaclawLLMProvider(corelib.MaclawLLMProvider{
		Name:       "My Antigravity ACP",
		Protocol:   "ACP",
		Key:        "should-be-cleared",
		ACPCommand: "  /usr/local/bin/agy  ",
		ACPArgs:    []string{"  acp  ", "", "  --stdio "},
		ACPCwd:     "  /tmp/work  ",
	})
	if p.Protocol != "acp" {
		t.Fatalf("protocol = %q, want acp", p.Protocol)
	}
	if p.Key != "" {
		t.Fatalf("key = %q, want empty", p.Key)
	}
	if p.Model != "acp" {
		t.Fatalf("model = %q, want acp", p.Model)
	}
	if p.URL != "acp://my-antigravity-acp" {
		t.Fatalf("url = %q, want acp://my-antigravity-acp", p.URL)
	}
	if p.ACPCommand != "/usr/local/bin/agy" {
		t.Fatalf("acp_command = %q, want trimmed", p.ACPCommand)
	}
	if len(p.ACPArgs) != 2 || p.ACPArgs[0] != "acp" || p.ACPArgs[1] != "--stdio" {
		t.Fatalf("acp_args = %#v, want [acp --stdio]", p.ACPArgs)
	}
	if p.ACPCwd != "/tmp/work" {
		t.Fatalf("acp_cwd = %q, want /tmp/work", p.ACPCwd)
	}
	if !isACPLLMProvider(p) {
		t.Fatal("expected isACPLLMProvider to be true")
	}
}

func TestACPLLMProviderConnectionShapeTracksCommandSpec(t *testing.T) {
	base := corelib.MaclawLLMProvider{
		Name:       "Gemini ACP",
		URL:        "acp://gemini",
		Model:      "acp",
		Protocol:   "acp",
		ACPCommand: "/usr/bin/gemini",
		ACPArgs:    []string{"--experimental-acp"},
	}
	same := base
	same.Key = "ignored"
	if !sameMaclawLLMProviderConnection(base, same) {
		t.Fatal("expected identical ACP providers to match even if key differs")
	}
	diffArgs := base
	diffArgs.ACPArgs = []string{"acp"}
	if sameMaclawLLMProviderConnection(base, diffArgs) {
		t.Fatal("expected different ACPArgs to invalidate connection match")
	}
	diffCmd := base
	diffCmd.ACPCommand = "/opt/gemini"
	if sameMaclawLLMProviderConnection(base, diffCmd) {
		t.Fatal("expected different ACPCommand to invalidate connection match")
	}
	diffCwd := base
	diffCwd.ACPCwd = "/tmp/other"
	if sameMaclawLLMProviderConnection(base, diffCwd) {
		t.Fatal("expected different ACPCwd to invalidate connection match")
	}
}

func TestACPLLMProviderEligibleWithoutAPIKeyWhenCurrent(t *testing.T) {
	p := corelib.MaclawLLMProvider{
		Name:     "OpenCode ACP",
		URL:      "acp://opencode",
		Model:    "acp",
		Protocol: "acp",
	}
	if !maclawLLMProviderEligibleForAssignment(p, "OpenCode ACP", "") {
		t.Fatal("expected current ACP provider to be eligible without API key")
	}
	if maclawLLMProviderEligibleForAssignment(p, "Other Provider", "") {
		t.Fatal("expected untested non-current ACP provider to stay ineligible")
	}
}

func TestDiscoverLocalACPProvidersExcludesBuiltinAndFindsMultiple(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MACLAW_DATA_DIR", tmp)
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	geminiPath := writeFakeExecutable(t, binDir, "gemini")
	opencodePath := writeFakeExecutable(t, binDir, "opencode")
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	invalidateLocalACPDiscoveryCache()

	app := &App{}
	res := app.DiscoverLocalACPProviders()
	if ok, _ := res["ok"].(bool); !ok {
		t.Fatalf("DiscoverLocalACPProviders ok=false: %#v", res)
	}
	candidates, _ := res["candidates"].([]ACPProviderCandidate)
	if len(candidates) < 2 {
		t.Fatalf("expected at least 2 discovered ACP candidates, got %#v", candidates)
	}
	foundGemini := false
	foundOpenCode := false
	for _, c := range candidates {
		if c.ID == "maclaw" {
			t.Fatal("built-in maclaw host target must not be offered as an LLM provider")
		}
		if c.ID == "gemini" && c.Command == geminiPath && c.URL == "acp://gemini" {
			foundGemini = true
		}
		if c.ID == "opencode" && c.Command == opencodePath && c.URL == "acp://opencode" {
			foundOpenCode = true
		}
	}
	if !foundGemini || !foundOpenCode {
		t.Fatalf("expected gemini and opencode candidates, got %#v", candidates)
	}
}

func TestTestMaclawLLMACPValidation(t *testing.T) {
	app := &App{}
	_, err := app.TestMaclawLLM(corelib.MaclawLLMConfig{
		URL:      "acp://custom",
		Model:    "acp",
		Protocol: "acp",
	})
	if err == nil {
		t.Fatal("expected error when ACP command cannot be resolved")
	}

	_, err = app.TestMaclawLLM(corelib.MaclawLLMConfig{
		URL:        "acp://custom",
		Model:      "acp",
		Protocol:   "acp",
		ACPCommand: "relative/path/acp",
	})
	if err == nil {
		t.Fatal("expected error when ACP command is not absolute")
	}

	fakeAgentAPI := writeFakeExecutable(t, t.TempDir(), "agentapi")
	_, err = app.TestMaclawLLM(corelib.MaclawLLMConfig{
		URL:        "acp://antigravity-agentapi",
		Model:      "acp",
		Protocol:   "acp",
		ACPCommand: fakeAgentAPI,
	})
	if err == nil || !strings.Contains(err.Error(), "agy acp") {
		t.Fatalf("expected actionable error pointing to agy acp, got %v", err)
	}
}

func TestDiscoverLocalACPProvidersSkipsAgentAPI(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MACLAW_DATA_DIR", tmp)
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	t.Setenv("PATH", "")

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".bat"
	}
	lsDir := filepath.Join(home, ".gemini", "antigravity", "bin")
	if err := os.MkdirAll(lsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lsDir, "agentapi"+ext), []byte("echo Usage"), 0o755); err != nil {
		t.Fatal(err)
	}
	invalidateLocalACPDiscoveryCache()

	app := &App{}
	res := app.DiscoverLocalACPProviders()
	candidates, _ := res["candidates"].([]ACPProviderCandidate)
	for _, c := range candidates {
		if c.ID == "antigravity-agentapi" || c.ID == "antigravity-cli" || isNonACPAgentAPI(c.ID, c.Command) {
			t.Fatalf("expected agentapi shim to be excluded from ACP provider discovery, got %#v", c)
		}
	}
}

func TestIsPiCLISpec(t *testing.T) {
	if !isPiCLISpec(`C:\Users\me\AppData\Roaming\npm\pi.cmd`, []string{"-p", "--mode", "json"}) {
		t.Fatal("expected pi.cmd with json mode to be recognized as Pi CLI")
	}
	if !isPiCLISpec("/usr/local/bin/pi", nil) {
		t.Fatal("expected pi binary to be recognized as Pi CLI")
	}
	if isPiCLISpec("/usr/local/bin/pi-acp", nil) {
		t.Fatal("expected pi-acp to be treated as ACP stdio, not Pi CLI")
	}
	if isPiCLISpec("/usr/local/bin/pi", []string{"acp"}) {
		t.Fatal("expected pi acp to be treated as ACP stdio, not Pi CLI")
	}
	if isPiCLISpec(`C:\Users\me\AppData\Local\agy\bin\agy.exe`, []string{"acp"}) {
		t.Fatal("expected agy.exe acp to be treated as ACP stdio, not Pi CLI")
	}
}

func TestFormatMessagesForACPCLI(t *testing.T) {
	sys, user := formatMessagesForACPCLI([]interface{}{
		map[string]any{"role": "system", "content": "You are helpful."},
		map[string]any{"role": "user", "content": "Hi there"},
	})
	if sys != "You are helpful." {
		t.Fatalf("sys = %q, want You are helpful.", sys)
	}
	if user != "Hi there" {
		t.Fatalf("user = %q, want Hi there", user)
	}

	_, multi := formatMessagesForACPCLI([]interface{}{
		map[string]any{"role": "user", "content": "First"},
		map[string]any{"role": "assistant", "content": "Reply"},
		map[string]any{"role": "user", "content": "Second"},
	})
	want := "User: First\n\nAssistant: Reply\n\nUser: Second"
	if multi != want {
		t.Fatalf("multi = %q, want %q", multi, want)
	}
}

func TestReadPiJSONStream(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Hello "}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"world"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hello world"}]}}`,
	}, "\n")
	var chunks []string
	got, err := readPiJSONStream(strings.NewReader(stream), func(tok string) {
		chunks = append(chunks, tok)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "Hello world" {
		t.Fatalf("got = %q, want Hello world", got)
	}
	if strings.Join(chunks, "") != "Hello world" {
		t.Fatalf("chunks = %#v, want Hello world", chunks)
	}

	fallback := `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Only final"}]}}`
	var fbChunks []string
	gotFB, err := readPiJSONStream(strings.NewReader(fallback), func(tok string) {
		fbChunks = append(fbChunks, tok)
	})
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if gotFB != "Only final" || strings.Join(fbChunks, "") != "Only final" {
		t.Fatalf("fallback got=%q chunks=%#v", gotFB, fbChunks)
	}
}

func TestNormalizePiRPCArgs(t *testing.T) {
	got := normalizePiRPCArgs([]string{"-p", "--mode", "json", "--no-tools", "--no-session"}, "anthropic/claude-sonnet-4-5")
	joined := strings.Join(got, " ")
	if strings.Contains(joined, " -p") || strings.HasPrefix(joined, "-p ") || strings.Contains(joined, "json") {
		t.Fatalf("expected legacy -p/--mode json to be stripped, got %#v", got)
	}
	if !strings.Contains(joined, "--mode rpc") {
		t.Fatalf("expected --mode rpc, got %#v", got)
	}
	if !strings.Contains(joined, "--model anthropic/claude-sonnet-4-5") {
		t.Fatalf("expected --model flag, got %#v", got)
	}

	defaultModel := normalizePiRPCArgs(nil, "acp")
	if strings.Contains(strings.Join(defaultModel, " "), "--model") {
		t.Fatalf("expected default sentinel model 'acp' not to pass --model, got %#v", defaultModel)
	}
}

func TestReadPiJSONStreamRPCErrorAndAgentEnd(t *testing.T) {
	errStream := `{"type":"response","command":"prompt","success":false,"error":"Not logged in"}`
	if _, err := readPiJSONStream(strings.NewReader(errStream), nil); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("expected RPC error 'Not logged in', got %v", err)
	}

	msgErrStream := `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"Token expired","content":[]}}`
	if _, err := readPiJSONStream(strings.NewReader(msgErrStream), nil); err == nil || !strings.Contains(err.Error(), "Token expired") {
		t.Fatalf("expected message_end error 'Token expired', got %v", err)
	}

	endStream := strings.Join([]string{
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Done"}}`,
		`{"type":"agent_end"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"IGNORED_AFTER_END"}}`,
	}, "\n")
	got, err := readPiJSONStream(strings.NewReader(endStream), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "Done" {
		t.Fatalf("got = %q, want Done (stop at agent_end)", got)
	}
}

func TestACPLimitedBuffer(t *testing.T) {
	b := &acpLimitedBuffer{max: 5}
	_, _ = b.Write([]byte("1234"))
	_, _ = b.Write([]byte("56789"))
	if b.String() != "12345" {
		t.Fatalf("acpLimitedBuffer = %q, want 12345", b.String())
	}
}

func TestCorelibLLMRoutesACPToRegisteredHandler(t *testing.T) {
	called := 0
	var gotTok string
	var gotReason string
	llm.RegisterACPRequestHandler(func(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, tools []map[string]interface{}, onToken, onReasoning llm.TokenCallback) (*llm.Response, error) {
		called++
		if onReasoning != nil {
			onReasoning("think")
		}
		if onToken != nil {
			onToken("hello")
		}
		return &llm.Response{
			Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "hello", ReasoningContent: "think"}, FinishReason: "stop"}},
		}, nil
	})
	t.Cleanup(func() {
		llm.RegisterACPRequestHandler(doACPLLMRequest)
	})

	cfg := corelib.MaclawLLMConfig{URL: "acp://antigravity", Protocol: "acp", Model: "acp"}
	resp, err := llm.DoOpenAIRequest(context.Background(), cfg, nil, nil, nil)
	if err != nil {
		t.Fatalf("DoOpenAIRequest ACP failed: %v", err)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "hello" {
		t.Fatalf("unexpected resp: %#v", resp)
	}

	resp, err = llm.DoOpenAIRequestStreamWithReasoning(context.Background(), cfg, nil, nil, nil, func(tok string) {
		gotTok += tok
	}, func(r string) {
		gotReason += r
	})
	if err != nil {
		t.Fatalf("DoOpenAIRequestStreamWithReasoning ACP failed: %v", err)
	}
	if called != 2 || gotTok != "hello" || gotReason != "think" || resp.Choices[0].Message.Content != "hello" {
		t.Fatalf("called=%d gotTok=%q gotReason=%q resp=%#v", called, gotTok, gotReason, resp)
	}

	resp, _, err = llm.DoOpenAIRequestRaw(context.Background(), cfg, nil, nil, nil)
	if err != nil {
		t.Fatalf("DoOpenAIRequestRaw ACP failed: %v", err)
	}
	if called != 3 || resp.Choices[0].Message.Content != "hello" {
		t.Fatalf("called=%d resp=%#v", called, resp)
	}
}

func TestReadPiJSONStreamWithReasoning(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"Plan: "}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"check."}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Answer"}}`,
		`{"type":"agent_end"}`,
	}, "\n")
	var tokens, thoughts string
	text, reasoning, stats, err := readPiJSONStreamWithReasoning(
		strings.NewReader(stream),
		func(d string) { tokens += d },
		func(d string) { thoughts += d },
		time.Now(),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if text != "Answer" || tokens != "Answer" {
		t.Fatalf("text=%q tokens=%q, want Answer", text, tokens)
	}
	if reasoning != "Plan: check." || thoughts != "Plan: check." {
		t.Fatalf("reasoning=%q thoughts=%q, want 'Plan: check.'", reasoning, thoughts)
	}
	if stats.chunks != 1 || stats.thoughtChunks != 2 {
		t.Fatalf("stats=%+v, want chunks=1 thoughtChunks=2", stats)
	}
}

func TestParsePiListModelsOutput(t *testing.T) {
	raw := strings.Join([]string{
		"provider         model                  context  max-out  thinking  images",
		"google-ai-ultra  gemini-3.5-flash-lite  1.0M     65.5K    yes       yes",
		"google-ai-ultra  gemini-4-carbon        1.0M     65.5K    yes       yes",
		"xai              grok-4.7               500K     500K     yes       yes",
		"google-ai-ultra  gemini-4-carbon        1.0M     65.5K    yes       yes",
	}, "\n")
	items := parsePiListModelsOutput(raw)
	if len(items) != 3 {
		t.Fatalf("expected 3 deduplicated models, got %#v", items)
	}
	if items[0].ID != "google-ai-ultra/gemini-3.5-flash-lite" ||
		items[1].ID != "google-ai-ultra/gemini-4-carbon" ||
		items[2].ID != "xai/grok-4.7" {
		t.Fatalf("unexpected model IDs: %#v", items)
	}
}

func TestFallbackProviderForRemovedACP(t *testing.T) {
	hub := corelib.MaclawLLMProvider{
		ID:           "hub-id",
		Name:         hubServiceProviderName,
		IsHubService: true,
		Model:        "default",
	}
	acp := corelib.MaclawLLMProvider{
		ID:       "acp-1",
		Name:     "Pi CLI",
		URL:      "acp://pi",
		Protocol: "acp",
		Model:    "acp",
	}
	other := corelib.MaclawLLMProvider{
		ID:                   "openai-1",
		Name:                 "OpenAI",
		Protocol:             "openai",
		ConnectionTestPassed: true,
	}

	got, ok := fallbackProviderForRemovedACP([]corelib.MaclawLLMProvider{hub, acp, other}, []corelib.MaclawLLMProvider{hub, other}, "acp-1")
	if !ok || got.ID != "hub-id" {
		t.Fatalf("expected fallback to MaClaw Official, got ok=%t %#v", ok, got)
	}

	got, ok = fallbackProviderForRemovedACP([]corelib.MaclawLLMProvider{acp, other}, []corelib.MaclawLLMProvider{other}, "acp-1")
	if !ok || got.ID != "openai-1" {
		t.Fatalf("expected fallback to verified provider when hub missing, got ok=%t %#v", ok, got)
	}

	if _, ok := fallbackProviderForRemovedACP([]corelib.MaclawLLMProvider{hub, other}, []corelib.MaclawLLMProvider{hub}, "openai-1"); ok {
		t.Fatal("must not auto-fallback when removing a non-ACP provider")
	}
}

func TestArchiverLLMCallerSkipsACPConfig(t *testing.T) {
	acpCfg := corelib.MaclawLLMConfig{
		URL:      "acp://antigravity",
		Protocol: "acp",
		Model:    "acp",
	}
	if isArchiverLLMConfigured(true, acpCfg) {
		t.Fatal("expected background extraction to be skipped for local ACP/CLI provider")
	}
	openAICfg := corelib.MaclawLLMConfig{
		URL:      "https://api.openai.com/v1",
		Protocol: "openai",
		Model:    "gpt-5.4",
	}
	if !isArchiverLLMConfigured(true, openAICfg) {
		t.Fatal("expected background extraction to remain enabled for normal HTTP provider")
	}
	if isArchiverLLMConfigured(false, openAICfg) {
		t.Fatal("expected unconfigured provider to return false")
	}
}

func TestFormatToolsForACPCLIAndParseToolCalls(t *testing.T) {
	tools := []map[string]interface{}{
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "web_search",
				"description": "Search the web for real-time information.",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query": map[string]interface{}{"type": "string"},
					},
				},
			},
		},
	}
	spec := formatToolsForACPCLI(tools)
	if !strings.Contains(spec, "web_search") || !strings.Contains(spec, "<tool_call>") {
		t.Fatalf("unexpected tool spec: %s", spec)
	}

	raw := "Let me check.\n<tool_call>{\"name\":\"web_search\",\"arguments\":{\"query\":\"重庆天气\"}}</tool_call>"
	cleaned, calls := parseACPToolCalls(raw, tools)
	if cleaned != "Let me check." {
		t.Fatalf("cleaned = %q, want 'Let me check.'", cleaned)
	}
	if len(calls) != 1 || calls[0].Function.Name != "web_search" || !strings.Contains(calls[0].Function.Arguments, "重庆天气") {
		t.Fatalf("unexpected calls: %#v", calls)
	}

	// Unknown tool names must be ignored so the model cannot invoke nonexistent tools.
	unknown := `<tool_call>{"name":"nonexistent_tool","arguments":{}}</tool_call>`
	cleaned2, calls2 := parseACPToolCalls(unknown, tools)
	if len(calls2) != 0 || cleaned2 != unknown {
		t.Fatalf("expected unknown tool to be ignored, got cleaned=%q calls=%#v", cleaned2, calls2)
	}
}

func TestACPToolStreamFilter(t *testing.T) {
	var emitted strings.Builder
	w, flush := newACPToolStreamFilter(func(d string) { emitted.WriteString(d) }, true)
	w("Checking ")
	w("<tool_")
	w("call>{\"name\":\"web_search\",\"arguments\":{}}</tool_call>")
	w(" trailing")
	flush()
	if got := emitted.String(); got != "Checking " {
		t.Fatalf("emitted = %q, want 'Checking '", got)
	}

	var plain strings.Builder
	w2, flush2 := newACPToolStreamFilter(func(d string) { plain.WriteString(d) }, true)
	w2("a < t")
	flush2()
	if got := plain.String(); got != "a < t" {
		t.Fatalf("plain = %q, want 'a < t'", got)
	}
}

func TestFormatMessagesForACPCLIToolHistory(t *testing.T) {
	_, user := formatMessagesForACPCLI([]interface{}{
		map[string]any{"role": "user", "content": "重庆天气"},
		map[string]any{
			"role":       "assistant",
			"content":    "",
			"tool_calls": []map[string]any{{"id": "c1", "function": map[string]any{"name": "web_search", "arguments": `{"query":"重庆天气"}`}}},
		},
		map[string]any{"role": "tool", "name": "web_search", "content": "晴 18°C"},
	})
	if !strings.Contains(user, "Assistant tool_calls:") || !strings.Contains(user, "Tool result (web_search): 晴 18°C") {
		t.Fatalf("unexpected formatted tool history: %s", user)
	}
}
