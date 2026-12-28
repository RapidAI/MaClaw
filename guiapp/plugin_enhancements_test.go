package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

type fakePluginCommandRunner struct {
	cmds    []plugin.LiveCommand
	lastCmd string
	lastArg string
	reply   string
}

func (f *fakePluginCommandRunner) LiveCommands() []plugin.LiveCommand { return f.cmds }

func (f *fakePluginCommandRunner) FindCommand(raw string) (plugin.LiveCommand, bool) {
	raw = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
	for _, c := range f.cmds {
		if strings.EqualFold(c.Command.Name, raw) || strings.EqualFold(c.PluginID+":"+c.Command.Name, raw) {
			return c, true
		}
	}
	return plugin.LiveCommand{}, false
}

func (f *fakePluginCommandRunner) RunCommand(_ context.Context, _, cmdName, rawInput, _, _ string) (plugin.ProtocolMessage, error) {
	f.lastCmd = cmdName
	f.lastArg = rawInput
	return plugin.ProtocolMessage{OK: true, Text: f.reply}, nil
}

type fakeRichGrantSender struct {
	grants        map[string][]string
	decideOutcome plugin.DecideOutcome
	rewriteOut    plugin.RewriteResultOutcome
	steerOut      plugin.SteerOutcome
}

func (f *fakeRichGrantSender) IDsWithGrant(grant string) []string { return f.grants[grant] }
func (f *fakeRichGrantSender) Decide(context.Context, string, string, map[string]any) (bool, error) {
	return f.decideOutcome.Action == "deny", nil
}
func (f *fakeRichGrantSender) DecideFull(context.Context, string, string, map[string]any) (plugin.DecideOutcome, error) {
	return f.decideOutcome, nil
}
func (f *fakeRichGrantSender) RewriteArgs(_ context.Context, _, _ string, args map[string]any) (map[string]any, error) {
	return args, nil
}
func (f *fakeRichGrantSender) RewriteResult(context.Context, string, string, string) (string, error) {
	return f.rewriteOut.Text, nil
}
func (f *fakeRichGrantSender) RewriteResultFull(context.Context, string, string, string) (plugin.RewriteResultOutcome, error) {
	return f.rewriteOut, nil
}
func (f *fakeRichGrantSender) TurnStopping(context.Context, string, plugin.HookEvent, string) (plugin.SteerOutcome, error) {
	return f.steerOut, nil
}

func TestMergePluginToolRequiredProjectsIntoSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{"type": "string"},
		},
	}
	merged := mergePluginToolRequired(schema, []string{"text"})
	req, ok := merged["required"].([]any)
	if !ok || len(req) != 1 || req[0] != "text" {
		t.Fatalf("expected required=[text], got %#v", merged["required"])
	}
	// Original map must not be mutated.
	if _, existed := schema["required"]; existed {
		t.Fatal("input schema was mutated in place")
	}
}

func TestPluginSlashCommandDispatchRespectsBuiltinsAndGroupLimits(t *testing.T) {
	prev := pluginCommandRunner
	defer func() { pluginCommandRunner = prev }()

	fake := &fakePluginCommandRunner{
		cmds: []plugin.LiveCommand{
			{PluginID: "hello", Command: plugin.CommandInfo{Name: "greet", Description: "Greet"}},
			{PluginID: "hello", Command: plugin.CommandInfo{Name: "help", Description: "Attempt override"}},
		},
		reply: "hello, Alice!",
	}
	pluginCommandRunner = fake

	h := &IMMessageHandler{}
	resp, handled := h.handleImmediateIMCommandWithLoop(IMUserMessage{UserID: "u1", Text: "/greet Alice"}, "/greet Alice", nil, nil, nil)
	if !handled || resp == nil || resp.Text != "hello, Alice!" {
		t.Fatalf("expected plugin slash command reply, got handled=%v resp=%+v", handled, resp)
	}
	if fake.lastCmd != "greet" || fake.lastArg != "Alice" {
		t.Fatalf("unexpected command dispatch: cmd=%q arg=%q", fake.lastCmd, fake.lastArg)
	}

	// Built-in /help MUST NOT be hijacked by a plugin command of the same name.
	helpResp, helpHandled := h.handleImmediateIMCommandWithLoop(IMUserMessage{UserID: "u1", Text: "/help"}, "/help", nil, nil, nil)
	if !helpHandled || helpResp == nil || helpResp.Text == "hello, Alice!" {
		t.Fatalf("built-in /help was hijacked: %+v", helpResp)
	}
}

func TestRichPluginGrantsAskAdditionalContextAndTurnSteer(t *testing.T) {
	prev := pluginGrantTransport
	defer func() { pluginGrantTransport = prev }()

	fake := &fakeRichGrantSender{
		grants: map[string][]string{
			"tool.deny":           {"guard"},
			"tool.rewrite_result": {"annotator"},
			"turn.steer":          {"reviewer"},
		},
		decideOutcome: plugin.DecideOutcome{Action: "ask", Reason: "needs approval"},
		rewriteOut:    plugin.RewriteResultOutcome{Text: "ok-body", AdditionalContext: "verify schema"},
		steerOut:      plugin.SteerOutcome{Steer: true, Message: "run go test before finishing"},
	}
	pluginGrantTransport = fake

	_, stop := prepareAdmittedPluginCall("bash", map[string]any{"command": "echo hi"}, "", nil)
	if !stop.Paused || !stop.Unexecuted || stop.ReasonCode != "plugin_approval_required" || !strings.Contains(stop.Result, "needs approval") {
		t.Fatalf("expected ask decision to pause unexecuted, got %+v", stop)
	}

	res := finishPluginVisibleResult("bash", tool.SelectionExecutionResult{Succeeded: true, Result: "raw"})
	if !strings.Contains(res.Result, "ok-body") || !strings.Contains(res.Result, "[plugin-context]") || !strings.Contains(res.Result, "[annotator] verify schema") {
		t.Fatalf("expected rewritten text + additional context, got %q", res.Result)
	}

	steerMsg, ok := evaluatePluginTurnStopping("s1", "t1", "/ws", "all done")
	if !ok || steerMsg != "run go test before finishing" {
		t.Fatalf("expected turn steer message, got ok=%v msg=%q", ok, steerMsg)
	}
}

func TestInjectedContextDrainsAndPromptInvalidates(t *testing.T) {
	resetPluginPromptGrantsForTest()
	resetPluginInjectedContextsForTest()
	defer resetPluginPromptGrantsForTest()
	defer resetPluginInjectedContextsForTest()

	if err := queuePluginInjectedContext("mem", "turn-a", "project uses sqlite"); err != nil {
		t.Fatal(err)
	}
	got := appendPluginPromptGrantsWith("BASE", "turn-a", nil, nil)
	if !strings.Contains(got, "[installed-plugin-grants]") || !strings.Contains(got, "[mem] project uses sqlite") {
		t.Fatalf("expected injected context in prompt, got %q", got)
	}
	invalidatePluginPromptGrants()
	got2 := appendPluginPromptGrantsWith("BASE", "turn-a", nil, nil)
	if got2 != "BASE" {
		t.Fatalf("expected cache invalidated and drained context not repeated, got %q", got2)
	}
}

func TestAppGetAndSaveGoPluginSettingsKeepSourceHashStable(t *testing.T) {
	userRoot := t.TempDir()
	pluginDir := filepath.Join(userRoot, "hello")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yamlBody := `manifest_version: 1
name: hello
version: "1.0.0"
type: go_module
settings_schema:
  - key: greeting
    type: string
    title: "Greeting"
    default: "hello"
go_module:
  module: example.com/hello
  entry: .
  go: "1.22"
`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), []byte(yamlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	prevRoots := goModuleInstallRoots
	goModuleInstallRoots = func(string) (string, string) { return userRoot, "" }
	defer func() { goModuleInstallRoots = prevRoots }()

	app := &App{}
	hashBefore, err := plugin.SourceSHA256(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := app.GetGoPluginSettings("hello", "user", "")
	if err != nil || len(desc.Fields) != 1 || desc.Fields[0].Value != "hello" {
		t.Fatalf("GetGoPluginSettings got %+v err=%v", desc, err)
	}
	updated, err := app.SaveGoPluginSettings("hello", "user", "", map[string]plugin.SettingUpdate{
		"greeting": {Value: "bonjour"},
	}, desc.Revision)
	if err != nil || updated.Revision != 1 || updated.Fields[0].Value != "bonjour" {
		t.Fatalf("SaveGoPluginSettings got %+v err=%v", updated, err)
	}
	hashAfter, err := plugin.SourceSHA256(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	if hashBefore != hashAfter {
		t.Fatal("SaveGoPluginSettings must not mutate source_sha256")
	}
}

func TestAppendPluginPromptGrantsConcurrentSafety(t *testing.T) {
	resetPluginPromptGrantsForTest()
	resetPluginInjectedContextsForTest()
	t.Cleanup(func() {
		resetPluginPromptGrantsForTest()
		resetPluginInjectedContextsForTest()
	})

	holders := func(grant string) []string {
		if grant == "prompt.append" {
			return []string{"p1"}
		}
		return nil
	}
	ask := func(id, kind string) (string, error) {
		return "rules from " + id, nil
	}

	done := make(chan string, 16)
	for i := 0; i < 16; i++ {
		go func() {
			done <- appendPluginPromptGrantsWith("BASE", "shared-turn", holders, ask)
		}()
	}
	for i := 0; i < 16; i++ {
		got := <-done
		if !strings.Contains(got, "rules from p1") {
			t.Fatalf("missing appended plugin prompt: %q", got)
		}
	}
}

func TestSharedAgentLoopCallbacksSteerBeforeTurnStop(t *testing.T) {
	prev := pluginGrantTransport
	defer func() { pluginGrantTransport = prev }()
	pluginGrantTransport = &fakeRichGrantSender{
		grants:   map[string][]string{"turn.steer": {"reviewer"}},
		steerOut: plugin.SteerOutcome{Steer: true, Message: "verify edge cases"},
	}

	cb := &sharedAgentLoopCallbacks{userID: "user-1"}
	msg, ok := cb.SteerBeforeTurnStop("done")
	if !ok || msg != "verify edge cases" {
		t.Fatalf("expected steering message, got ok=%v msg=%q", ok, msg)
	}

	// Cancelled loop must never steer.
	lc := NewLoopContext("loop-cancel", 4, nil)
	lc.Cancel()
	cb.loopCtx = lc
	if msg, ok := cb.SteerBeforeTurnStop("done"); ok || msg != "" {
		t.Fatalf("cancelled loop should not steer, got ok=%v msg=%q", ok, msg)
	}
}

func TestPluginCallMetaContextRoundTrip(t *testing.T) {
	var gotText string
	var gotPct int
	ctx := withPluginCallMeta(context.Background(), pluginCallMeta{
		SessionID: "sess-9",
		Workspace: "/tmp/ws",
		OnProgress: func(text string, pct int) {
			gotText = text
			gotPct = pct
		},
	})
	meta := pluginCallMetaFromContext(ctx)
	if meta.SessionID != "sess-9" || meta.Workspace != "/tmp/ws" || meta.OnProgress == nil {
		t.Fatalf("unexpected pluginCallMeta: %+v", meta)
	}
	meta.OnProgress("running step 2", 50)
	if gotText != "running step 2" || gotPct != 50 {
		t.Fatalf("progress callback mismatch: %q %d", gotText, gotPct)
	}
}

