package localrelay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// "Always allow" on a write must whitelist the FOLDER the person opened,
// not the file path the prompt named: a root that points at a file matches
// nothing else in that folder and the next file would ask again.
func TestFetchAlwaysAllowWhitelistsTheDestinationFolder(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true, NetworkEnabled: true,
			Roots: []Root{{Path: filepath.Join(r.home, BaseFolder), Write: true}},
			Callers: map[string]CallerAccess{
				string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	folder := filepath.Join(r.home, "Dropbox")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	var got Prompt
	r.agent.Ask = func(ctx context.Context, p Prompt) Answer {
		r.prompts.Add(1)
		got = p
		return AnswerAlways
	}
	r.agent.Fetch = func(context.Context, string, int64) (*http.Response, error) {
		// The approval has already happened; failing here only keeps the
		// test off the network.
		return nil, errors.New("no network in test")
	}
	req := Request{
		BotID: "b1", BotName: "Bot 1", Op: OpFetch,
		Path: folder, Name: "report.txt", Size: 0, URL: "/x", Ref: "bf_test",
	}
	if _, err := r.broker.Fetch(context.Background(), r.key, req, 5*time.Second); err == nil {
		t.Fatal("fetch with no server should fail after the approval")
	}
	if got.Kind != "write" || got.Folder != folder {
		t.Fatalf("prompt = %+v, want Folder %s", got, folder)
	}
	if len(r.remembered) != 1 || r.remembered[0].Path != folder || !r.remembered[0].Write {
		t.Fatalf("remembered entries = %+v, want the folder %s writable", r.remembered, folder)
	}
}

// lan_copy has the same write approval as a plain write: "always allow"
// opens the folder the file landed in for every caller.
func TestLanCopyAlwaysAllowWhitelistsTheDestinationFolder(t *testing.T) {
	data := []byte("lan-folder-bytes")
	fake := startFakeLANSSH(t, data)
	r := newRig(t, Settings{}, func(context.Context, Prompt) Answer { return AnswerAlways })
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true, NetworkEnabled: true,
			Roots: []Root{{Path: filepath.Join(r.home, BaseFolder), Write: true}},
			Callers: map[string]CallerAccess{
				string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	folder := filepath.Join(r.home, "Dropbox")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	req := lanCopyTestRequest(t, fake)
	req.Path = folder
	if _, err := r.broker.LanCopy(context.Background(), r.key, req, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, wl := range r.remembered {
		if wl.Path == folder && wl.Write {
			found = true
		}
		if wl.Path != "" && wl.Path != folder {
			t.Fatalf("whitelisted %q, want only the destination folder %q", wl.Path, folder)
		}
	}
	if !found {
		t.Fatalf("remembered = %+v, want folder %s", r.remembered, folder)
	}
}

// A destination folder that does not exist is refused before the network
// side runs: no prompt and no SSH command to the remote machine.
func TestLanCopyRefusesABadLocalDestinationBeforeAskingOrDialing(t *testing.T) {
	fake := startFakeLANSSH(t, []byte("never sent"))
	r := newRig(t, Settings{}, nil) // Ask returns once and counts prompts.
	r.agent.Load = func() Settings { return DefaultSettings(r.home).Normalize() }
	req := lanCopyTestRequest(t, fake)
	req.Path = filepath.Join(r.home, "does-not-exist")
	_, err := r.broker.LanCopy(context.Background(), r.key, req, 10*time.Second)
	if CodeOf(err) != CodeNotFound {
		t.Fatalf("code = %q err = %v, want not_found for the missing destination", CodeOf(err), err)
	}
	if n := r.prompts.Load(); n != 0 {
		t.Fatalf("a bad destination asked the person %d times", n)
	}
	fake.mu.Lock()
	cmds := append([]string(nil), fake.commands...)
	fake.mu.Unlock()
	if len(cmds) != 0 {
		t.Fatalf("a bad destination opened SSH and ran %v", cmds)
	}
}

func tcpRelayConnPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return client, <-accepted
}

// Pipe reports both byte counts after the copies finish, including a
// half-closed peer; the counters must match the bytes each way.
func TestPipeCountsBothDirections(t *testing.T) {
	a, aPeer := tcpRelayConnPair(t)
	defer aPeer.Close()
	b, bPeer := tcpRelayConnPair(t)
	defer bPeer.Close()
	type result struct{ up, down int64 }
	done := make(chan result, 1)
	go func() {
		up, down := Pipe(a, b)
		done <- result{up, down}
	}()
	payloadA := bytes.Repeat([]byte("a"), 8<<10)  // a -> b
	payloadB := bytes.Repeat([]byte("b"), 12<<10) // b -> a
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = aPeer.Write(payloadA)
		_ = aPeer.(*net.TCPConn).CloseWrite()
	}()
	go func() {
		defer wg.Done()
		_, _ = bPeer.Write(payloadB)
		_ = bPeer.(*net.TCPConn).CloseWrite()
	}()
	gotB := make(chan []byte, 1)
	gotA := make(chan []byte, 1)
	go func() { data, _ := io.ReadAll(bPeer); gotB <- data }()
	go func() { data, _ := io.ReadAll(aPeer); gotA <- data }()
	wg.Wait()
	select {
	case got := <-gotA:
		if !bytes.Equal(got, payloadB) {
			t.Fatalf("b->a received %d bytes, want %d", len(got), len(payloadB))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("b->a stream never finished")
	}
	select {
	case got := <-gotB:
		if !bytes.Equal(got, payloadA) {
			t.Fatalf("a->b received %d bytes, want %d", len(got), len(payloadA))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a->b stream never finished")
	}
	select {
	case res := <-done:
		if res.up != int64(len(payloadA)) || res.down != int64(len(payloadB)) {
			t.Fatalf("Pipe counted up=%d down=%d, want %d and %d", res.up, res.down, len(payloadA), len(payloadB))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Pipe never returned")
	}
}

// "Always allow" on a third-party MCP server lands in the shared MCP list:
// another caller uses that server without a question of its own, while a
// caller that is turned off stays refused.
func TestAlwaysAllowThirdPartyMCPJoinsTheSharedWhitelist(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, Settings{}, func(context.Context, Prompt) Answer { return AnswerAlways })
	settings := Settings{
		FilesEnabled: true,
		Callers: map[string]CallerAccess{
			string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
			string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
		},
	}
	r.agent.Load = func() Settings { return settings }
	r.agent.Remember = func(k string, wl WhitelistEntry) error {
		settings.Approved = append(settings.Approved, k)
		if wl.MCP != "" {
			settings.MCPAllow = append(settings.MCPAllow, wl.MCP)
		}
		r.remembered = append(r.remembered, wl)
		return nil
	}
	r.agent.MCP = func(context.Context, string, string, string) (string, error) { return "ok", nil }

	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, BotID: "b1", BotName: "Bot 1", Server: "Files", Tool: "list"}); err != nil {
		t.Fatal(err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("prompts = %d, want 1", r.prompts.Load())
	}
	if len(r.remembered) != 1 || !strings.EqualFold(r.remembered[0].MCP, "files") {
		t.Fatalf("remembered = %+v, want MCP files", r.remembered)
	}
	settings = settings.Normalize()
	if !settings.MCPAllowed("files") {
		t.Fatalf("the server is not on the shared MCP list: %+v", settings)
	}
	// Another caller shares the answer without a question of its own.
	if _, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, Caller: string(CallerCloudAgent), BotID: "a1", BotName: "Agent", Server: "files", Tool: "read"}); err != nil {
		t.Fatal(err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("the shared MCP list asked another caller: prompts = %d", r.prompts.Load())
	}
	// A caller that is turned off is refused before the shared list is read.
	settings.Callers[string(CallerCloudAgent)] = CallerAccess{Files: AccessModeDenied, Network: AccessModeAsk}
	_, err := r.broker.Call(ctx, r.key, Request{Op: OpMCP, Caller: string(CallerCloudAgent), BotID: "a1", Server: "files", Tool: "read"})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("denied caller used the shared MCP list: %v", err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("a denied caller asked: prompts = %d", r.prompts.Load())
	}
	// The list is normalized case-insensitively.
	dup := Settings{FilesEnabled: true, MCPAllow: []string{"Files", "files", " files ", ""}}.Normalize()
	if len(dup.MCPAllow) != 1 {
		t.Fatalf("MCPAllow dedup = %v", dup.MCPAllow)
	}
}
