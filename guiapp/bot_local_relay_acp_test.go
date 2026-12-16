package guiapp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestInjectACPAuthTokenOnlyRewritesInitialize(t *testing.T) {
	line := []byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":1}}")
	got := injectACPAuthToken(line, "host-token")
	var msg map[string]any
	if err := json.Unmarshal(got, &msg); err != nil {
		t.Fatalf("rewritten line is not JSON: %v (%s)", err, got)
	}
	params, _ := msg["params"].(map[string]any)
	if params["authToken"] != "host-token" {
		t.Fatalf("authToken = %v, want host-token", params["authToken"])
	}
	if params["protocolVersion"] != float64(1) {
		t.Fatalf("other params were dropped: %#v", params)
	}

	override := injectACPAuthToken([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"authToken\":\"stale\"}}"), "host-token")
	var over map[string]any
	_ = json.Unmarshal(override, &over)
	overParams, _ := over["params"].(map[string]any)
	if overParams["authToken"] != "host-token" {
		t.Fatalf("client supplied token was not overridden: %s", override)
	}

	other := []byte("{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"session/new\",\"params\":{}}")
	if string(injectACPAuthToken(other, "host-token")) != string(other) {
		t.Fatalf("a non-initialize line was rewritten")
	}
	bad := []byte("not json\n")
	if string(injectACPAuthToken(bad, "host-token")) != string(bad) {
		t.Fatalf("malformed input was rewritten")
	}
	if string(injectACPAuthToken(line, "   ")) != string(line) {
		t.Fatalf("an empty token must not rewrite the line")
	}
}

func TestACPTokenConnInjectsAcrossSplitWrites(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	lines := make(chan string, 2)
	go func() {
		br := bufio.NewReader(server)
		for i := 0; i < 2; i++ {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			lines <- line
		}
	}()
	wrapped := &acpTokenConn{Conn: client, token: "tok-abc"}
	init := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n"
	if n, err := wrapped.Write([]byte(init[:12])); err != nil || n != 12 {
		t.Fatalf("first half write: n=%d err=%v", n, err)
	}
	if n, err := wrapped.Write([]byte(init[12:])); err != nil || n != len(init)-12 {
		t.Fatalf("second half write: n=%d err=%v", n, err)
	}
	next := "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"session/new\",\"params\":{}}\n"
	if n, err := wrapped.Write([]byte(next)); err != nil || n != len(next) {
		t.Fatalf("next write: n=%d err=%v", n, err)
	}
	read := func() string {
		select {
		case line := <-lines:
			return line
		case <-time.After(2 * time.Second):
			t.Fatal("the ACP host did not receive the line")
			return ""
		}
	}
	first := read()
	var msg map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(first)), &msg); err != nil {
		t.Fatalf("first line not JSON: %v", err)
	}
	params, _ := msg["params"].(map[string]any)
	if msg["method"] != "initialize" || params["authToken"] != "tok-abc" {
		t.Fatalf("first line = %s, want initialize with injected token", first)
	}
	if second := read(); second != next {
		t.Fatalf("second line = %q, want %q", second, next)
	}
}

func TestLocalRelayACPInjectsProcessTokenAndForwards(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	h := &acpHost{listener: ln, token: "host-secret-token"}
	// Isolate the local model config: the Mode B fast-fail check reads it,
	// and this test only covers the token injection and forwarding.
	app := &App{acpHost: h, testHomeDir: t.TempDir()}

	received := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		received <- line
		_, _ = c.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n"))
		_, _ = io.Copy(io.Discard, br)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := app.localRelayACP(ctx)
	if err != nil {
		t.Fatalf("localRelayACP: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":1}}\n")); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	var line string
	select {
	case line = <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("the local ACP host did not receive initialize")
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &msg); err != nil {
		t.Fatalf("host got invalid JSON: %v", err)
	}
	params, _ := msg["params"].(map[string]any)
	if msg["method"] != "initialize" || params["authToken"] != "host-secret-token" {
		t.Fatalf("host got %s, want initialize with the process token", line)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	reply := make([]byte, 64)
	n, err := conn.Read(reply)
	if err != nil {
		t.Fatalf("read host reply: %v", err)
	}
	if !strings.Contains(string(reply[:n]), "\"ok\":true") {
		t.Fatalf("host reply = %q", reply[:n])
	}
}
