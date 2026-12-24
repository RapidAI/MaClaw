package guiapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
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
