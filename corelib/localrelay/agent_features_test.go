package localrelay

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReachCheckDoesNotAskThePerson(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	dialed := 0
	r.agent.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
		dialed++
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}
	resp, err := r.broker.Call(context.Background(), r.key, Request{Op: OpReachCheck, BotID: "b1", Host: "192.168.1.9", Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Addr != "192.168.1.9:22" {
		t.Fatalf("resp %+v", resp)
	}
	if n := r.prompts.Load(); n != 0 {
		t.Fatalf("reach_check asked the person %d times, want 0", n)
	}
	if dialed != 1 {
		t.Fatalf("dialed %d times, want 1", dialed)
	}

	// A caller denied network access is refused before any connect.
	settings.Callers = map[string]CallerAccess{
		string(CallerMBot): {Files: AccessModeAsk, Network: AccessModeDenied},
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReachCheck, BotID: "b1", Host: "192.168.1.9", Port: 22})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("denied caller: %v", err)
	}
	if dialed != 1 || r.prompts.Load() != 0 {
		t.Fatalf("denied probe dialed=%d prompts=%d", dialed, r.prompts.Load())
	}

	// Network turned off is a disabled switch, not a reachable answer.
	settings.Callers = nil
	settings.NetworkEnabled = false
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReachCheck, BotID: "b1", Host: "192.168.1.9", Port: 22})
	if CodeOf(err) != CodeDisabled {
		t.Fatalf("network off: %v", err)
	}

	// A failed connect is an answered CANNOT REACH, not an unknown.
	settings.NetworkEnabled = true
	r.agent.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
		return nil, errors.New("i/o timeout")
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReachCheck, BotID: "b1", Host: "192.168.1.9", Port: 22})
	if CodeOf(err) != CodeFailed {
		t.Fatalf("dial failure: %v", err)
	}
}

func TestReadTextAndWriteTextUseTheFilePolicy(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	docs := filepath.Join(r.home, "Downloads")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(docs, "note.txt")
	if err := os.WriteFile(src, []byte("hello 文本"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := r.broker.Call(context.Background(), r.key, Request{Op: OpReadText, BotID: "b1", Path: src})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Text != "hello 文本" || resp.Size != int64(len("hello 文本")) {
		t.Fatalf("read_text resp %+v", resp)
	}

	// write_text creates a new file and never overwrites an existing one.
	w, err := r.broker.Call(context.Background(), r.key, Request{Op: OpWriteText, BotID: "b4", BotName: "Bot 4", Name: "saved.txt", Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "saved.txt" || w.Size != 5 {
		t.Fatalf("write_text resp %+v", w)
	}
	w2, err := r.broker.Call(context.Background(), r.key, Request{Op: OpWriteText, BotID: "b4", BotName: "Bot 4", Name: "saved.txt", Text: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if w2.Path == w.Path || w2.Name == "saved.txt" {
		t.Fatalf("write_text overwrote an existing file: %+v vs %+v", w2, w)
	}
	if body, _ := os.ReadFile(w.Path); string(body) != "first" {
		t.Fatalf("first saved file changed: %q", body)
	}
	if body, _ := os.ReadFile(w2.Path); string(body) != "second" {
		t.Fatalf("second saved file: %q", body)
	}

	// Non-UTF-8 and oversized inputs are refused with a clear code.
	bin := filepath.Join(docs, "binary.bin")
	if err := os.WriteFile(bin, []byte{0xff, 0xfe, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReadText, BotID: "b1", Path: bin})
	if CodeOf(err) != CodeInvalid {
		t.Fatalf("binary read_text: %v", err)
	}
	big := strings.Repeat("a", MaxTextBytes+1)
	if err := os.WriteFile(src, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReadText, BotID: "b1", Path: src})
	if CodeOf(err) != CodeTooLarge {
		t.Fatalf("large read_text: %v", err)
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpWriteText, BotID: "b4", BotName: "Bot 4", Name: "big.txt", Text: big})
	if CodeOf(err) != CodeTooLarge {
		t.Fatalf("large write_text: %v", err)
	}

	// A caller turned off for files is refused for text operations too.
	settings.Callers = map[string]CallerAccess{string(CallerMBot): {Files: AccessModeDenied, Network: AccessModeAsk}}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpReadText, BotID: "b1", Path: src})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("denied read_text: %v", err)
	}
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpWriteText, BotID: "b4", BotName: "Bot 4", Name: "x.txt", Text: "x"})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("denied write_text: %v", err)
	}
}

func TestReadTextAcceptsExactlyTheLimit(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	docs := filepath.Join(r.home, "Downloads")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	exact := strings.Repeat("a", MaxTextBytes)
	path := filepath.Join(docs, "exact.txt")
	if err := os.WriteFile(path, []byte(exact), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := r.broker.Call(context.Background(), r.key, Request{Op: OpReadText, BotID: "b1", Path: path})
	if err != nil || !resp.OK || len(resp.Text) != MaxTextBytes || resp.Size != int64(MaxTextBytes) {
		t.Fatalf("exact limit ok=%v size=%d len=%d err=%v", resp.OK, resp.Size, len(resp.Text), err)
	}
}

func TestAuditEventBoundsOversizedTargets(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	got := make(chan AuditEvent, 1)
	r.agent.Audit = func(ev AuditEvent) {
		select {
		case got <- ev:
		default:
		}
	}
	_, _ = r.broker.Call(context.Background(), r.key, Request{
		Op: OpReadText, BotID: "b1",
		Path: strings.Repeat("a", 100000), Host: strings.Repeat("h", 50000),
	})
	var ev AuditEvent
	select {
	case ev = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("no audit event was recorded")
	}
	if len([]rune(ev.Path)) != 513 || !strings.HasSuffix(ev.Path, "…") {
		t.Fatalf("audit path runes=%d, want 513", len([]rune(ev.Path)))
	}
	if len([]rune(ev.Host)) != 257 || !strings.HasSuffix(ev.Host, "…") {
		t.Fatalf("audit host runes=%d, want 257", len([]rune(ev.Host)))
	}
}

func TestBotlogErrorRedactsSecretsEchoedByATool(t *testing.T) {
	logDir := t.TempDir()
	t.Setenv("MACLAW_BOT_LOG_DIR", logDir)
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	r.agent.MCP = func(ctx context.Context, serverID, toolName, argsJSON string) (string, error) {
		return "", errors.New("tool failed for args " + argsJSON)
	}
	args := `{"ssh":{"secret":"hunter2-secret"}}`
	_, _ = r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "botlog-redact", Server: "maclaw", Tool: "ssh", Args: args})
	raw, err := os.ReadFile(filepath.Join(logDir, "botlog-redact.log"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "hunter2-secret") || !strings.Contains(text, "••••") {
		t.Fatalf("bot log leaked a tool argument: %q", text)
	}
}

func TestAuditEventRecordsRequestWithoutSecrets(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	got := make(chan AuditEvent, 1)
	r.agent.Audit = func(ev AuditEvent) {
		select {
		case got <- ev:
		default:
		}
	}
	r.agent.MCP = func(ctx context.Context, serverID, toolName, argsJSON string) (string, error) {
		return "ok", nil
	}
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "b1", BotName: "Bot 1", RunID: "run-1", Server: "files", Tool: "read", Args: `{"password":"top-secret"}`})
	if err != nil {
		t.Fatal(err)
	}
	var ev AuditEvent
	select {
	case ev = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("no audit event was recorded")
	}
	if ev.Op != OpMCP || ev.BotID != "b1" || ev.Server != "files" || ev.Tool != "read" || ev.Result != "ok" || ev.Caller != string(CallerMBot) {
		t.Fatalf("audit event %+v", ev)
	}
	if strings.Contains(ev.Error, "top-secret") || ev.Path != "" || ev.Host != "" {
		t.Fatalf("audit event leaked request details: %+v", ev)
	}
}

func TestAuditErrorRedactsSecretsEchoedByATool(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home)
	r.agent.Load = func() Settings { return settings }
	got := make(chan AuditEvent, 1)
	r.agent.Audit = func(ev AuditEvent) {
		select {
		case got <- ev:
		default:
		}
	}
	r.agent.MCP = func(ctx context.Context, serverID, toolName, argsJSON string) (string, error) {
		return "", errors.New("tool failed for args " + argsJSON)
	}
	args := `{"ssh":{"password":"top-secret"},"list":["hunter2-secret"]}`
	_, _ = r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "b1", Server: "maclaw", Tool: "ssh", Args: args})
	var ev AuditEvent
	select {
	case ev = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("no audit event was recorded")
	}
	if strings.Contains(ev.Error, "top-secret") || strings.Contains(ev.Error, "hunter2-secret") {
		t.Fatalf("audit error leaked a tool argument: %+v", ev)
	}
	if !strings.Contains(ev.Error, "••••") || strings.Contains(ev.Error, "\n") {
		t.Fatalf("audit error was not redacted and flattened: %q", ev.Error)
	}

	// Request-level SSH secrets are redacted too, including their JSON
	// encoding when the secret contains characters Marshal escapes.
	secret := "p&ss<word-secret"
	esc, _ := json.Marshal(secret)
	msg := "auth failed for " + secret + " and " + string(esc[1:len(esc)-1]) + ", key=" + strings.Repeat("K", 16) + ", pass=" + secret
	plain := auditErrorText(Request{Password: secret, PrivateKey: strings.Repeat("K", 16), KeyPassphrase: secret}, errors.New(msg))
	if strings.Contains(plain, secret) || strings.Contains(plain, "p&") || strings.Contains(plain, "KKKK") {
		t.Fatalf("audit error kept a request secret: %q", plain)
	}
}
