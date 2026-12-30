package remote

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestLineLooksLikePagerPrompt(t *testing.T) {
	cases := []struct {
		name           string
		line           string
		allowBareColon bool
		want           bool
	}{
		{name: "plain END", line: "(END)", allowBareColon: true, want: true},
		{name: "ansi reverse END", line: "\x1b[7m(END)\x1b[27m", allowBareColon: true, want: true},
		{name: "cr redrawn END", line: "(END)\r(END)\r", allowBareColon: true, want: true},
		{name: "less status END", line: "lines 1-24/24 (END)", allowBareColon: false, want: true},
		{name: "more percentage", line: "--More--(42%)", allowBareColon: true, want: true},
		{name: "less -M lines", line: "lines 1-24/100 24%", allowBareColon: true, want: true},
		{name: "bare colon pending", line: "\x1b[K:", allowBareColon: true, want: true},
		{name: "bare colon completed line rejected", line: ":", allowBareColon: false, want: false},
		{name: "password prompt rejected", line: "Password:", allowBareColon: true, want: false},
		{name: "shell prompt rejected", line: "[mayong@db01 maclaw-src]$ ", allowBareColon: true, want: false},
		{name: "normal log line rejected", line: "FETCH_RC=0", allowBareColon: true, want: false},
		{name: "prose mentioning lines rejected", line: "lines changed in commit", allowBareColon: true, want: false},
		{name: "completed commit message ending in END rejected", line: "fix: handle (END)", allowBareColon: false, want: false},
		{name: "less search miss press RETURN pending", line: "Pattern not found  (press RETURN)", allowBareColon: true, want: true},
		{name: "completed line with press RETURN rejected", line: "Pattern not found  (press RETURN)", allowBareColon: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lineLooksLikePagerPrompt(tc.line, tc.allowBareColon); got != tc.want {
				t.Fatalf("lineLooksLikePagerPrompt(%q, %v) = %v, want %v", tc.line, tc.allowBareColon, got, tc.want)
			}
		})
	}
}

func parseSSHEnvPayload(payload []byte) (string, string, bool) {
	if len(payload) < 4 {
		return "", "", false
	}
	kLen := int(binary.BigEndian.Uint32(payload[:4]))
	payload = payload[4:]
	if len(payload) < kLen+4 {
		return "", "", false
	}
	key := string(payload[:kLen])
	payload = payload[kLen:]
	vLen := int(binary.BigEndian.Uint32(payload[:4]))
	payload = payload[4:]
	if len(payload) < vLen {
		return "", "", false
	}
	return key, string(payload[:vLen]), true
}

func TestSSHPTYSessionSetsDefaultNonInteractivePagerEnv(t *testing.T) {
	signer := testSSHSigner(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	var mu sync.Mutex
	seenEnv := make(map[string]string)
	envDone := make(chan struct{})

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			return nil, nil
		},
	}
	serverConfig.AddHostKey(signer)

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		serverConn, channels, requests, handshakeErr := ssh.NewServerConn(conn, serverConfig)
		if handshakeErr != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for channel := range channels {
			if channel.ChannelType() != "session" {
				_ = channel.Reject(ssh.UnknownChannelType, "only session")
				continue
			}
			ch, chRequests, chErr := channel.Accept()
			if chErr != nil {
				continue
			}
			go func() {
				for req := range chRequests {
					switch req.Type {
					case "env":
						if k, v, ok := parseSSHEnvPayload(req.Payload); ok {
							mu.Lock()
							seenEnv[k] = v
							mu.Unlock()
						}
						_ = req.Reply(true, nil)
					case "pty-req":
						_ = req.Reply(true, nil)
					case "shell":
						_ = req.Reply(true, nil)
						close(envDone)
						_, _ = io.Copy(io.Discard, ch)
						_ = ch.Close()
						return
					default:
						_ = req.Reply(false, nil)
					}
				}
			}()
		}
		_ = serverConn.Close()
	}()

	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "deploy",
		Auth:            []ssh.AuthMethod{ssh.Password("test-password")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	session := NewSSHPTYSession(client, "deploy@test:22")
	if err := session.Start(SSHSessionSpec{
		HostConfig: SSHHostConfig{User: "deploy", Host: "test", Port: 22, KeepaliveInterval: 10 * time.Second},
		Env:        map[string]string{"PAGER": "more"},
	}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer session.Close()

	select {
	case <-envDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for shell start")
	}

	mu.Lock()
	defer mu.Unlock()
	if seenEnv["PAGER"] != "more" {
		t.Fatalf("PAGER = %q, want caller override %q", seenEnv["PAGER"], "more")
	}
	for _, want := range [][2]string{
		{"GIT_PAGER", "cat"},
		{"SYSTEMD_PAGER", "cat"},
		{"MANPAGER", "cat"},
		{"LESS", "-FRX"},
	} {
		if seenEnv[want[0]] != want[1] {
			t.Fatalf("%s = %q, want %q", want[0], seenEnv[want[0]], want[1])
		}
	}
}

// startTestPagerSSHServer starts an SSH server whose shell simulates a pager
// (less): upon receiving any command line it prints outputText and then waits
// ignoring Ctrl+C (0x03). Only receiving 'q' exits the pager and prints a
// fresh shell prompt.
func startTestPagerSSHServer(t *testing.T, outputText string) string {
	t.Helper()
	signer := testSSHSigner(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			return nil, nil
		},
	}
	serverConfig.AddHostKey(signer)

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				serverConn, channels, requests, handshakeErr := ssh.NewServerConn(conn, serverConfig)
				if handshakeErr != nil {
					return
				}
				go func() {
					for req := range requests {
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
					}
				}()
				for channel := range channels {
					if channel.ChannelType() != "session" {
						_ = channel.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, chRequests, chErr := channel.Accept()
					if chErr != nil {
						continue
					}
					go func() {
						for req := range chRequests {
							switch req.Type {
							case "env", "pty-req":
								_ = req.Reply(true, nil)
							case "shell":
								_ = req.Reply(true, nil)
								go func() {
									_, _ = io.WriteString(ch, "[mayong@db01 ~]$ ")
									buf := make([]byte, 256)
									inPager := false
									for {
										n, rerr := ch.Read(buf)
										if n > 0 {
											chunk := buf[:n]
											if !inPager {
												if strings.Contains(string(chunk), "\n") {
													inPager = true
													_, _ = io.WriteString(ch, outputText)
												}
											} else {
												for _, b := range chunk {
													if b == 'q' {
														inPager = false
														_, _ = io.WriteString(ch, "\n[mayong@db01 ~]$ ")
														break
													}
													// Ctrl+C (0x03) is intentionally ignored like less.
												}
											}
										}
										if rerr != nil {
											_ = ch.Close()
											return
										}
									}
								}()
								return
							default:
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
				_ = serverConn.Close()
			}()
		}
	}()
	return listener.Addr().String()
}

func TestWaitForOutputAutoExitsPagerPrompt(t *testing.T) {
	addr := startTestPagerSSHServer(t, "8c5ac93b chore: latest commit\n\x1b[7m(END)\x1b[27m")
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	mgr := NewSSHSessionManager(NewSSHPool())
	t.Cleanup(mgr.Close)

	session, err := mgr.Create(SSHSessionSpec{
		HostConfig: SSHHostConfig{
			User:              "mayong",
			Host:              host,
			Port:              port,
			Password:          "test-password",
			KeepaliveInterval: 10 * time.Second,
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Wait briefly for initial prompt.
	time.Sleep(300 * time.Millisecond)
	before := session.LineCount()
	if err := mgr.WriteInput(session.ID, "sudo git log -1"); err != nil {
		t.Fatalf("WriteInput() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	lines, status := mgr.WaitForOutputContext(ctx, session.ID, before, 10*time.Second)
	elapsed := time.Since(start)

	if elapsed >= 8*time.Second {
		t.Fatalf("WaitForOutputContext took %v, expected auto-exit from pager well before deadline", elapsed)
	}
	outcome, out := ClassifySSHWaitOutcome(lines, status, ctx.Err())
	if outcome != SSHOutcomeSettled {
		t.Fatalf("outcome = %v, want settled; output=%q", outcome, out)
	}
	if !strings.Contains(out, "8c5ac93b") {
		t.Fatalf("output missing commit line: %q", out)
	}
}

func TestWaitForOutputDeadlineExitsPagerWhenCtrlCIgnored(t *testing.T) {
	// Simulate a pager screen whose pendingLine is not a recognized prompt,
	// only trailing '~' lines (like less empty rows), so it hits the deadline
	// and must recover via 'q' after Ctrl+C is ignored.
	addr := startTestPagerSSHServer(t, "8c5ac93b commit\n~\n~\n~\n~\n")
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	mgr := NewSSHSessionManager(NewSSHPool())
	t.Cleanup(mgr.Close)

	session, err := mgr.Create(SSHSessionSpec{
		HostConfig: SSHHostConfig{
			User:              "mayong",
			Host:              host,
			Port:              port,
			Password:          "test-password",
			KeepaliveInterval: 10 * time.Second,
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	time.Sleep(300 * time.Millisecond)
	before := session.LineCount()
	if err := mgr.WriteInput(session.ID, "sudo git log -1"); err != nil {
		t.Fatalf("WriteInput() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	lines, status := mgr.WaitForOutputContext(ctx, session.ID, before, 1200*time.Millisecond)

	outcome, out := ClassifySSHWaitOutcome(lines, status, ctx.Err())
	if outcome != SSHOutcomeInterrupted {
		t.Fatalf("outcome = %v, want interrupted (recovered via 'q' instead of unobserved); output=%q", outcome, out)
	}
}
