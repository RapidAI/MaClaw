package localrelay

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestThirdPartyMCPAsksAndBuiltinDoesNot(t *testing.T) {
	var called atomic.Int32
	var got atomic.Value
	r := newRig(t, Settings{}, func(ctx context.Context, p Prompt) Answer {
		got.Store(p)
		return AnswerOnce
	})
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerMBot): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	r.agent.MCP = func(ctx context.Context, server, tool, args string) (string, error) {
		called.Add(1)
		return "ok:" + server + ":" + tool, nil
	}
	ctx := context.Background()
	resp, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, BotID: "b1", BotName: "Bot 1", Server: "files", Tool: "list", Args: "{}"})
	if err != nil || resp.Text != "ok:files:list" {
		t.Fatalf("third-party MCP: resp=%+v err=%v", resp, err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("prompts = %d, want 1", r.prompts.Load())
	}
	p, _ := got.Load().(Prompt)
	if p.Kind != "mcp" || !strings.Contains(p.Target, "files") || !strings.Contains(p.Target, "list") {
		t.Fatalf("prompt = %+v", p)
	}
	// The once answer covers the next call of the same server.
	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, BotID: "b1", Server: "files", Tool: "read", Args: "{}"}); err != nil {
		t.Fatal(err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("the once answer asked again: prompts = %d", r.prompts.Load())
	}
	// The app's own task service is gated by its host switch, not by a prompt.
	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, BotID: "b1", Server: "maclaw", Tool: "knowledge_search", Args: "{}"}); err != nil {
		t.Fatal(err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("the built-in task service asked: prompts = %d", r.prompts.Load())
	}
	if called.Load() != 3 {
		t.Fatalf("MCP calls = %d, want 3", called.Load())
	}
}

func TestThirdPartyMCPDeniedAndFull(t *testing.T) {
	var called atomic.Int32
	r := newRig(t, Settings{}, func(context.Context, Prompt) Answer { return AnswerDeny })
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerMBot): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	r.agent.MCP = func(ctx context.Context, server, tool, args string) (string, error) {
		called.Add(1)
		return "ok", nil
	}
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "b1", Server: "third", Tool: "run"})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("refused MCP call: %v", err)
	}
	if called.Load() != 0 {
		t.Fatalf("a refused MCP server was run %d times", called.Load())
	}
	// Full access does not ask.
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerMBot): {Files: AccessModeFull, Network: AccessModeAsk},
			},
		}
	}
	before := r.prompts.Load()
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "b1", Server: "third", Tool: "run"}); err != nil {
		t.Fatalf("full access refused MCP: %v", err)
	}
	if r.prompts.Load() != before {
		t.Fatalf("full access asked %d times", r.prompts.Load()-before)
	}
	if called.Load() != 1 {
		t.Fatalf("full MCP calls = %d, want 1", called.Load())
	}
	// A caller with files turned off is refused before any question.
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerMBot): {Files: AccessModeDenied, Network: AccessModeAsk},
			},
		}
	}
	before = r.prompts.Load()
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpMCP, BotID: "b1", Server: "third", Tool: "run"})
	if CodeOf(err) != CodeDenied || r.prompts.Load() != before {
		t.Fatalf("denied caller: err=%v prompts delta=%d", err, r.prompts.Load()-before)
	}
}

func TestPingHidesRootsFromADeniedCaller(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Roots:        []Root{{Path: filepath.Join(r.home, BaseFolder), Write: true}},
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeDenied, Network: AccessModeAsk},
			},
		}
	}
	resp, err := r.broker.Call(context.Background(), r.key, Request{Op: OpPing, Caller: string(CallerCloudAgent), BotID: "agent-1", BotName: "Agent"})
	if err != nil || resp.Summary == nil {
		t.Fatalf("ping: resp=%+v err=%v", resp, err)
	}
	if resp.Summary.FilePermission != string(AccessModeDenied) {
		t.Fatalf("file permission = %q", resp.Summary.FilePermission)
	}
	if len(resp.Summary.Roots) != 0 || resp.Summary.BotFolder != "" {
		t.Fatalf("a denied caller saw the folders: %+v", resp.Summary)
	}
}

// The caller kind is part of the approval key: a remembered cloud agent
// answer must not let the MBot caller use the same bot id and target.
func TestApprovalKeysAreScopedToTheCaller(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			Approved:       []string{approvalKey(CallerCloudAgent, "same", "net:10.9.9.9:22")},
			Callers: map[string]CallerAccess{
				string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpCheckDial, BotID: "same", Caller: string(CallerCloudAgent), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("the cloud agent's remembered answer was lost: %v", err)
	}
	if r.prompts.Load() != 0 {
		t.Fatalf("the cloud agent asked %d times", r.prompts.Load())
	}
	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpCheckDial, BotID: "same", Caller: string(CallerMBot), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("MBot question: %v", err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("MBot used the cloud agent's answer: prompts = %d", r.prompts.Load())
	}

	// Old keys ("bot|class") stay valid for the MBot caller only.
	r2 := newRig(t, Settings{}, nil)
	r2.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			Approved:       []string{"b1|net:10.9.9.9:22"},
			Callers: map[string]CallerAccess{
				string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	if _, err := r2.broker.Call(ctx, r2.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerMBot), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("the legacy MBot approval was lost: %v", err)
	}
	if r2.prompts.Load() != 0 {
		t.Fatalf("MBot asked again despite a legacy approval")
	}
}

// MkdirAll for the bot folder must not follow a symlink out of the writable
// root and create folders outside it before the path policy runs.
func TestWriteFolderDoesNotCreateOutsideThroughSymlink(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	settings := DefaultSettings(r.home).Normalize()
	r.agent.Load = func() Settings { return settings }
	botDir := settings.BotFolder("Bot 1", "b1")
	outside := filepath.Join(r.home, "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(botDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(botDir, "escape")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	ctx := context.Background()
	_, err := r.broker.Call(ctx, r.key, Request{
		Op: OpCheckWrite, BotID: "b1", BotName: "Bot 1",
		Path: filepath.Join(botDir, "escape", "sub"), Name: "a.txt",
	})
	if CodeOf(err) != CodeNotFound {
		t.Fatalf("write through a symlink: code=%q err=%v", CodeOf(err), err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "sub")); !os.IsNotExist(statErr) {
		t.Fatalf("MkdirAll created a folder outside the allowed root: %v", statErr)
	}
	// A normal subfolder of the bot folder is still made on first use.
	normal := filepath.Join(botDir, "newsub")
	if _, err := r.broker.Call(ctx, r.key, Request{
		Op: OpCheckWrite, BotID: "b1", BotName: "Bot 1", Path: normal, Name: "a.txt",
	}); err != nil {
		t.Fatalf("normal bot subfolder: %v", err)
	}
	if info, err := os.Stat(normal); err != nil || !info.IsDir() {
		t.Fatalf("normal subfolder was not created: %v", err)
	}
}

// lan_copy asks the host's HostKey hook for the first key and refuses the
// copy when the hook rejects a changed key.
func TestLanCopyHostKeyHookIsAskedAndCanRefuse(t *testing.T) {
	data := []byte("host-key-check")
	fake := startFakeLANSSH(t, data)
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		s := DefaultSettings(r.home)
		s.Permission = PermissionFull
		return s
	}
	var gotHost, gotKeyType string
	r.agent.HostKey = func(host string, key ssh.PublicKey) error {
		gotHost = host
		if key != nil {
			gotKeyType = key.Type()
		}
		return nil
	}
	req := lanCopyTestRequest(t, fake)
	resp, err := r.broker.LanCopy(context.Background(), r.key, req, 20*time.Second)
	if err != nil || resp.State != "done" {
		t.Fatalf("lan copy with host key hook: resp=%+v err=%v", resp, err)
	}
	wantHost := net.JoinHostPort("127.0.0.1", strconv.Itoa(req.Port))
	if gotHost != wantHost || gotKeyType == "" {
		t.Fatalf("host key hook got host=%q type=%q, want host=%q", gotHost, gotKeyType, wantHost)
	}

	r2 := newRig(t, Settings{}, nil)
	r2.agent.Load = func() Settings {
		s := DefaultSettings(r2.home)
		s.Permission = PermissionFull
		return s
	}
	r2.agent.HostKey = func(string, ssh.PublicKey) error { return errors.New("changed key") }
	_, err = r2.broker.LanCopy(context.Background(), r2.key, lanCopyTestRequest(t, fake), 20*time.Second)
	if err == nil || !strings.Contains(err.Error(), "changed key") {
		t.Fatalf("a refused host key was accepted: %v", err)
	}
}
