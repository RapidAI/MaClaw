package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunTaskLocalRelayTransportUsesBridgeAndKeepsTokenLocal(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	served := make(chan error, 1)
	sawInitialize := make(chan string, 1)
	go func() {
		defer serverConn.Close()
		scanner := bufio.NewScanner(serverConn)
		scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
		writer := bufio.NewWriter(serverConn)
		defer writer.Flush()
		for scanner.Scan() {
			line := scanner.Text()
			var env map[string]json.RawMessage
			if json.Unmarshal([]byte(line), &env) != nil {
				continue
			}
			var method string
			_ = json.Unmarshal(env["method"], &method)
			id, hasID := env["id"]
			switch method {
			case "initialize":
				sawInitialize <- line
				writeFakeFrame(writer, id, hasID, map[string]any{
					"protocolVersion":   ProtocolVersion,
					"agentCapabilities": DefaultAgentCapabilities(),
					"agentInfo":         map[string]any{"name": "fake-relay-agent", "version": "1"},
				})
			case "session/new":
				writeFakeFrame(writer, id, hasID, map[string]any{"sessionId": "relay-session"})
			case "session/prompt":
				writeFakeNotification(writer, "session/update", map[string]any{
					"sessionId": "relay-session",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "done through local relay"},
					},
				})
				writeFakeFrame(writer, id, hasID, map[string]any{"stopReason": StopEndTurn})
			default:
				writeFakeFrame(writer, id, hasID, map[string]any{})
			}
		}
		served <- scanner.Err()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dialed := 0
	result, err := RunTask(ctx, RunnerConfig{
		Transport:   "localrelay",
		Cwd:         "/Users/person/project",
		Token:       "local-secret-token",
		AutoApprove: true,
		DialContext: func(ctx context.Context) (net.Conn, error) {
			dialed++
			return clientConn, nil
		},
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if dialed != 1 {
		t.Fatalf("DialContext called %d times, want 1", dialed)
	}
	if result.Text != "done through local relay" {
		t.Fatalf("text = %q", result.Text)
	}
	if result.StopReason != StopEndTurn {
		t.Fatalf("stop reason = %q", result.StopReason)
	}
	initLine := <-sawInitialize
	if strings.Contains(initLine, "local-secret-token") || strings.Contains(initLine, "authToken") {
		t.Fatalf("the local ACP token travelled to the cloud client: %s", initLine)
	}
	var initMsg struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(initLine), &initMsg); err != nil || initMsg.Method != "initialize" {
		t.Fatalf("initialize line = %q (%v)", initLine, err)
	}
}

// The local-relay agent works on the person's computer. The cloud client must
// not advertise its own filesystem to that agent or answer fs/read_text_file
// from the cloud workspace.
func TestRunTaskLocalRelayDoesNotServeCloudFiles(t *testing.T) {
	root := t.TempDir()
	secretPath := filepath.Join(root, "cloud-secret.txt")
	if err := os.WriteFile(secretPath, []byte("cloud-only-secret"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	clientConn, serverConn := net.Pipe()
	initLine := make(chan string, 1)
	reverseReply := make(chan string, 1)
	go func() {
		defer serverConn.Close()
		scanner := bufio.NewScanner(serverConn)
		scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
		writer := bufio.NewWriter(serverConn)
		var promptID json.RawMessage
		for scanner.Scan() {
			line := scanner.Bytes()
			var env map[string]json.RawMessage
			if json.Unmarshal(line, &env) != nil {
				continue
			}
			method := ""
			if raw, ok := env["method"]; ok {
				_ = json.Unmarshal(raw, &method)
			}
			id, hasID := env["id"]
			if method == "" && hasID {
				if strings.TrimSpace(string(id)) == "99" {
					reverseReply <- string(append([]byte(nil), line...))
					if len(promptID) > 0 {
						writeFakeFrame(writer, promptID, true, map[string]any{"stopReason": StopEndTurn})
						promptID = nil
					}
				}
				continue
			}
			switch method {
			case "initialize":
				initLine <- string(append([]byte(nil), line...))
				writeFakeFrame(writer, id, hasID, map[string]any{
					"protocolVersion":   ProtocolVersion,
					"agentCapabilities": DefaultAgentCapabilities(),
					"agentInfo":         map[string]any{"name": "fake-relay-agent", "version": "1"},
				})
			case "session/new":
				writeFakeFrame(writer, id, hasID, map[string]any{"sessionId": "relay-session"})
			case "session/prompt":
				promptID = append(json.RawMessage(nil), id...)
				reqLine, _ := encodeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      99,
					"method":  "fs/read_text_file",
					"params":  map[string]any{"path": secretPath},
				})
				_, _ = writer.Write(reqLine)
				_ = writer.Flush()
			default:
				writeFakeFrame(writer, id, hasID, map[string]any{})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := RunTask(ctx, RunnerConfig{
		Transport:   "localrelay",
		Cwd:         root,
		AutoApprove: true,
		DialContext: func(ctx context.Context) (net.Conn, error) {
			return clientConn, nil
		},
	}, "please read the file")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	select {
	case init := <-initLine:
		if strings.Contains(init, "readTextFile") || strings.Contains(init, "writeTextFile") {
			t.Fatalf("localrelay initialize advertised cloud fs capabilities: %s", init)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no initialize request arrived")
	}
	select {
	case reply := <-reverseReply:
		if strings.Contains(reply, "cloud-only-secret") {
			t.Fatalf("the local agent read a cloud file: %s", reply)
		}
		if !strings.Contains(reply, "\"error\"") {
			t.Fatalf("fs/read_text_file reply = %s, want a method-not-found error", reply)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the reverse fs request got no answer")
	}
}

func TestRunTaskLocalRelayNeedsBridgeDialer(t *testing.T) {
	_, err := RunTask(context.Background(), RunnerConfig{Transport: "localrelay"}, "task")
	if err == nil || !strings.Contains(err.Error(), "local bridge") {
		t.Fatalf("err = %v, want a missing local bridge error", err)
	}
}
