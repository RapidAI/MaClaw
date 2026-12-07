package localrelay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type fakeLANSSH struct {
	addr     string
	password string
	data     []byte
	name     string
	catOnly  bool
	close    func()

	mu       sync.Mutex
	commands []string
}

func startFakeLANSSH(t *testing.T, data []byte) *fakeLANSSH {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLANSSH{password: "test-password", data: data, name: "report.txt"}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() == "tester" && string(password) == f.password {
				return nil, nil
			}
			return nil, fmt.Errorf("bad login")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.addr = ln.Addr().String()
	f.close = func() { _ = ln.Close() }
	t.Cleanup(f.close)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serveConn(conn, cfg)
		}
	}()
	return f
}

func (f *fakeLANSSH) serveConn(conn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only session")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go f.serveSession(ch, requests)
	}
}

func splitSSHCommand(payload []byte) string {
	var body struct{ Command string }
	if ssh.Unmarshal(payload, &body) != nil {
		return ""
	}
	return body.Command
}

func (f *fakeLANSSH) serveSession(ch ssh.Channel, requests <-chan *ssh.Request) {
	defer ch.Close()
	for req := range requests {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		cmd := splitSSHCommand(req.Payload)
		f.mu.Lock()
		f.commands = append(f.commands, cmd)
		f.mu.Unlock()
		_ = req.Reply(true, nil)
		if strings.HasPrefix(cmd, "scp -f -- ") {
			f.serveSCP(ch)
		} else if strings.HasPrefix(cmd, "cat < ") {
			_, _ = ch.Write(f.data)
			f.exit(ch, 0)
		} else {
			f.exit(ch, 127)
		}
		return
	}
}

func (f *fakeLANSSH) exit(ch ssh.Channel, status uint32) {
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	_ = ch.Close()
}

func readOneByte(r io.Reader) byte {
	var one [1]byte
	if _, err := io.ReadFull(r, one[:]); err != nil {
		return 255
	}
	return one[0]
}

func (f *fakeLANSSH) serveSCP(ch ssh.Channel) {
	if readOneByte(ch) != 0 {
		return
	}
	if f.catOnly {
		_, _ = ch.Write([]byte{1})
		_, _ = ch.Write([]byte("scp: command not found\n"))
		f.exit(ch, 127)
		return
	}
	_, _ = fmt.Fprintf(ch, "C0644 %d %s\n", len(f.data), f.name)
	if readOneByte(ch) != 0 {
		return
	}
	_, _ = ch.Write(f.data)
	_, _ = ch.Write([]byte{0})
	if readOneByte(ch) != 0 {
		return
	}
	f.exit(ch, 0)
}

func lanCopyTestRequest(t *testing.T, f *fakeLANSSH) Request {
	t.Helper()
	_, portText, err := net.SplitHostPort(f.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return Request{
		BotID: "b4", BotName: "Bot 4", RunID: "run-lan",
		Host: "127.0.0.1", Port: port, User: "tester", Password: f.password,
		RemotePath: "/home/tester/report.txt",
	}
}

func TestLanCopyThroughGUI(t *testing.T) {
	data := bytes.Repeat([]byte("lan-copy-"), 10000)
	fake := startFakeLANSSH(t, data)
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings { return DefaultSettings(r.home) }
	var events []TransferEvent
	var mu sync.Mutex
	r.agent.Notify = func(ev TransferEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	// An existing same-named file must survive; the copy gets a fresh name.
	folder := DefaultSettings(r.home).BotFolder("Bot 4", "b4")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "report.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := r.broker.LanCopy(context.Background(), r.key, lanCopyTestRequest(t, fake), 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if resp.State != "done" || filepath.Base(resp.Path) != "report (1).txt" || resp.Size != int64(len(data)) {
		t.Fatalf("resp %+v", resp)
	}
	got, err := os.ReadFile(resp.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved bytes err=%v len=%d", err, len(got))
	}
	if old, _ := os.ReadFile(filepath.Join(folder, "report.txt")); string(old) != "old" {
		t.Fatal("existing file overwritten")
	}
	// The folder is on the shared list, so only the host is asked about.
	if n := r.prompts.Load(); n != 1 {
		t.Fatalf("network approvals = %d, want 1", n)
	}
	fake.mu.Lock()
	commands := append([]string(nil), fake.commands...)
	fake.mu.Unlock()
	if len(commands) != 1 || !strings.HasPrefix(commands[0], "scp -f -- ") || strings.Contains(commands[0], ";") {
		t.Fatalf("remote commands %#v", commands)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 || events[len(events)-1].State != "done" || events[len(events)-1].Done != int64(len(data)) {
		t.Fatalf("events %+v", events)
	}
}

func TestLanCopyCatFallback(t *testing.T) {
	data := []byte("cat fallback bytes")
	fake := startFakeLANSSH(t, data)
	fake.catOnly = true
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		s := DefaultSettings(r.home)
		s.Permission = PermissionFull
		return s
	}
	resp, err := r.broker.LanCopy(context.Background(), r.key, lanCopyTestRequest(t, fake), 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(resp.Path)
	if string(got) != string(data) {
		t.Fatalf("got %q", got)
	}
	fake.mu.Lock()
	commands := append([]string(nil), fake.commands...)
	fake.mu.Unlock()
	if len(commands) != 2 || !strings.HasPrefix(commands[0], "scp -f -- ") || !strings.HasPrefix(commands[1], "cat < ") {
		t.Fatalf("fallback commands %#v", commands)
	}
}

func TestLanCopySizeCapBeforeWriteApproval(t *testing.T) {
	data := make([]byte, (1<<20)+1)
	fake := startFakeLANSSH(t, data)
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		s := DefaultSettings(r.home)
		s.MaxTransferMB = 1
		return s
	}
	_, err := r.broker.LanCopy(context.Background(), r.key, lanCopyTestRequest(t, fake), 20*time.Second)
	if CodeOf(err) != CodeTooLarge {
		t.Fatalf("err %v", err)
	}
	if n := r.prompts.Load(); n != 1 {
		t.Fatalf("only the network approval should have happened, got %d prompts", n)
	}
	entries, readErr := os.ReadDir(DefaultSettings(r.home).BotFolder("Bot 4", "b4"))
	if readErr == nil && len(entries) != 0 {
		t.Fatalf("files written: %v", entries)
	}
}

func TestLanRemoteOperandKeepsShellMetacharactersInsideOnePath(t *testing.T) {
	stripSingleQuoted := func(text string) string {
		var out strings.Builder
		insideSingle, insideDouble := false, false
		for _, r := range text {
			switch {
			case r == 39 && !insideDouble:
				insideSingle = !insideSingle
				continue
			case r == '"' && !insideSingle:
				insideDouble = !insideDouble
				continue
			}
			if !insideSingle && !insideDouble {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	for _, remote := range []string{
		"/tmp/report.txt;touch /tmp/pwned",
		"/tmp/$(touch pwned).txt",
		"/tmp/`touch pwned`.txt",
		"/tmp/a'\";touch pwned;.txt",
		"~/reports/a b';touch pwned;.txt",
	} {
		got := lanRemoteOperand(remote)
		rest := stripSingleQuoted(got)
		if strings.Contains(rest, ";") || strings.Contains(rest, "$(") || strings.Contains(rest, "`") {
			t.Fatalf("%q left shell-active text outside single quotes: %q (rest %q)", remote, got, rest)
		}
	}
	if got := lanRemoteOperand("~/a b.txt"); got != `"$HOME"/'a b.txt'` {
		t.Fatalf("tilde operand %q", got)
	}
}
