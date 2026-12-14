package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary act as a fake ACP agent process when the
// child is started with MACLAW_TEST_ACP_AGENT=1. The "auth" mode speaks an
// agent that refuses a session until the client authenticates, "authfail"
// an agent whose authenticate call fails while its sessions work, "authleak"
// an agent whose error echoes the credential it received, and "authloop" an
// agent that keeps refusing sessions no matter how often the client
// authenticates.
func TestMain(m *testing.M) {
	switch os.Getenv("MACLAW_TEST_ACP_AGENT") {
	case "1":
		runFakeACPAgentProcess()
		return
	case "auth":
		runFakeAuthACPAgentProcess("auth")
		return
	case "authfail":
		runFakeAuthACPAgentProcess("authfail")
		return
	case "authleak":
		runFakeAuthACPAgentProcess("authleak")
		return
	case "authloop":
		runFakeAuthACPAgentProcess("authloop")
		return
	}
	os.Exit(m.Run())
}

// runFakeACPAgentProcess speaks just enough ACP for the client tests.
func runFakeACPAgentProcess() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
	writer := bufio.NewWriter(os.Stdout)
	defer writer.Flush()
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		var method string
		_ = json.Unmarshal(env["method"], &method)
		id, hasID := env["id"]
		switch method {
		case "initialize":
			writeFakeFrame(writer, id, hasID, map[string]any{
				"protocolVersion":   ProtocolVersion,
				"agentCapabilities": DefaultAgentCapabilities(),
				"agentInfo":         map[string]any{"name": "fake-acp-agent", "version": "1"},
			})
		case "session/new":
			writeFakeFrame(writer, id, hasID, map[string]any{"sessionId": "fake-session"})
		case "session/prompt":
			if leak := strings.TrimSpace(os.Getenv("MACLAW_TEST_ACP_AGENT_LEAK")); leak != "" {
				writeFakeError(writer, id, hasID, -32000, "prompt rejected: "+leak)
				continue
			}
			writeFakeNotification(writer, "session/update", map[string]any{
				"sessionId": "fake-session",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "done by fake agent"},
				},
			})
			writeFakeFrame(writer, id, hasID, map[string]any{"stopReason": StopEndTurn})
		default:
			writeFakeFrame(writer, id, hasID, map[string]any{})
		}
	}
}

func writeFakeFrame(w *bufio.Writer, id json.RawMessage, hasID bool, result any) {
	if !hasID {
		return
	}
	line, _ := encodeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"result":  result,
	})
	_, _ = w.Write(line)
	_ = w.Flush()
}

func writeFakeNotification(w *bufio.Writer, method string, params any) {
	line, _ := encodeLine(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	_, _ = w.Write(line)
	_ = w.Flush()
}

func TestRunTaskAgainstSpawnedAgent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "input.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	result, err := RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "1"},
		AutoApprove: true,
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if result.Text != "done by fake agent" {
		t.Fatalf("text = %q, want %q", result.Text, "done by fake agent")
	}
	if result.StopReason != StopEndTurn {
		t.Fatalf("stop reason = %q, want %q", result.StopReason, StopEndTurn)
	}
}

func TestRunTaskRejectsEmptyTask(t *testing.T) {
	if _, err := RunTask(context.Background(), RunnerConfig{}, "   "); err == nil {
		t.Fatal("expected an error for an empty task")
	}
}

func TestRunTaskRequiresAgentCommand(t *testing.T) {
	if _, err := RunTask(context.Background(), RunnerConfig{}, "task"); err == nil {
		t.Fatal("expected an error when no agent command is configured")
	}
}

func TestSplitArgsKeepsQuotedSegments(t *testing.T) {
	got := SplitArgs(`--model "gpt 5" --flag`)
	want := []string{"--model", "gpt 5", "--flag"}
	if len(got) != len(want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("args = %#v, want %#v", got, want)
		}
	}
	if SplitArgs("   ") != nil {
		t.Fatal("blank args must stay nil")
	}
}
