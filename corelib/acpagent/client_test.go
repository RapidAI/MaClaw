package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeAgent is an in-process ACP agent used to exercise the client.
type fakeAgent struct {
	conn net.Conn

	mu      sync.Mutex
	pending map[string]chan map[string]any
	nextID  atomic.Int64
}

func newFakeAgent(t *testing.T, handler func(*fakeAgent, string, json.RawMessage) (any, *RPCError)) (*Client, *fakeAgent) {
	t.Helper()
	clientSide, agentSide := net.Pipe()
	agent := &fakeAgent{conn: agentSide, pending: map[string]chan map[string]any{}}
	go agent.serve(handler)
	client := NewClient(clientSide, clientSide)
	client.SetCloser(clientSide)
	t.Cleanup(func() { _ = client.Close() })
	return client, agent
}

func (a *fakeAgent) serve(handler func(*fakeAgent, string, json.RawMessage) (any, *RPCError)) {
	scanner := bufio.NewScanner(a.conn)
	scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		methodRaw, hasMethod := env["method"]
		idRaw, hasID := env["id"]
		if !hasMethod {
			// A response to a request this agent sent earlier.
			a.deliverResponse(string(idRaw), env)
			continue
		}
		var method string
		_ = json.Unmarshal(methodRaw, &method)
		params := env["params"]

		switch method {
		case "initialize":
			a.reply(idRaw, hasID, map[string]any{
				"protocolVersion":   ProtocolVersion,
				"agentCapabilities": DefaultAgentCapabilities(),
				"agentInfo":         map[string]any{"name": "fake-agent", "version": "1"},
			})
		case "session/new":
			a.reply(idRaw, hasID, map[string]any{"sessionId": "sess-1"})
		case "session/prompt":
			a.notify("session/update", map[string]any{
				"sessionId": "sess-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "hello"},
				},
			})
			a.reply(idRaw, hasID, map[string]any{"stopReason": StopEndTurn})
		default:
			if handler == nil {
				a.reply(idRaw, hasID, nil, newRPCError(CodeMethodNotFound, method))
				continue
			}
			result, rpcErr := handler(a, method, params)
			a.reply(idRaw, hasID, result, rpcErr)
		}
	}
}

func (a *fakeAgent) reply(id json.RawMessage, hasID bool, result any, rpcErr ...*RPCError) {
	if !hasID {
		return
	}
	msg := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": result}
	if len(rpcErr) > 0 && rpcErr[0] != nil {
		msg = map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "error": rpcErr[0]}
	}
	line, _ := encodeLine(msg)
	_, _ = a.conn.Write(line)
}

func (a *fakeAgent) notify(method string, params any) {
	line, _ := encodeLine(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	_, _ = a.conn.Write(line)
}

// ask sends an agent→client request and waits for the client answer.
func (a *fakeAgent) ask(ctx context.Context, method string, params any) (map[string]any, error) {
	id := fmt.Sprintf("ask-%d", a.nextID.Add(1))
	ch := make(chan map[string]any, 1)
	a.mu.Lock()
	a.pending[id] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}()

	line, _ := encodeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if _, err := a.conn.Write(line); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp := <-ch:
		return resp, nil
	}
}

func (a *fakeAgent) deliverResponse(id string, env map[string]json.RawMessage) {
	// JSON-RPC ids travel as raw JSON, so a string id keeps its quotes.
	key := strings.Trim(id, "\"")
	a.mu.Lock()
	ch := a.pending[key]
	a.mu.Unlock()
	if ch == nil {
		return
	}
	converted := make(map[string]any, len(env))
	for key, value := range env {
		converted[key] = value
	}
	select {
	case ch <- converted:
	default:
	}
}

func TestClientInitializeSessionPrompt(t *testing.T) {
	client, _ := newFakeAgent(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	init, err := client.Initialize(ctx, InitializeParams{ClientInfo: ImplementationInfo{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if init.ProtocolVersion != ProtocolVersion {
		t.Fatalf("protocol version = %d, want %d", init.ProtocolVersion, ProtocolVersion)
	}

	sessionID, err := client.SessionNew(ctx, "/tmp/work", nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if sessionID != "sess-1" {
		t.Fatalf("session id = %q, want sess-1", sessionID)
	}

	updates := make(chan SessionUpdateParams, 4)
	client.SetUpdateHandler(func(p SessionUpdateParams) { updates <- p })

	stop, err := client.SessionPrompt(ctx, sessionID, []ContentBlock{{Type: "text", Text: "hi"}})
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}
	if stop != StopEndTurn {
		t.Fatalf("stop reason = %q, want %q", stop, StopEndTurn)
	}

	select {
	case update := <-updates:
		if update.SessionID != "sess-1" {
			t.Fatalf("update session id = %q", update.SessionID)
		}
		if update.Update["sessionUpdate"] != "agent_message_chunk" {
			t.Fatalf("update kind = %v", update.Update["sessionUpdate"])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no session/update received")
	}
}

func TestClientRejectsUnsupportedProtocolVersion(t *testing.T) {
	clientSide, agentSide := net.Pipe()
	defer agentSide.Close()
	go func() {
		scanner := bufio.NewScanner(agentSide)
		for scanner.Scan() {
			line, _ := encodeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage("1"),
				"result": map[string]any{
					"protocolVersion":   ProtocolVersion + 1,
					"agentCapabilities": DefaultAgentCapabilities(),
				},
			})
			_, _ = agentSide.Write(line)
		}
	}()
	client := NewClient(clientSide, clientSide)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.Initialize(ctx, InitializeParams{})
	if !errors.Is(err, ErrUnsupportedProtocolVersion) {
		t.Fatalf("err = %v, want ErrUnsupportedProtocolVersion", err)
	}
}

func TestClientAnswersPermissionRequest(t *testing.T) {
	client, agent := newFakeAgent(t, nil)
	client.SetReverseHandler(DefaultReverseHandler(nil, func(context.Context, PermissionRequest) (PermissionDecision, error) {
		return PermissionDecision{OptionID: "allow-once"}, nil
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := agent.ask(ctx, "session/request_permission", map[string]any{
		"sessionId":  "sess-1",
		"toolCallId": "call-1",
		"toolName":   "bash",
		"options": []map[string]any{
			{"optionId": "allow-once", "name": "Allow", "kind": PermissionAllowOnce},
		},
	})
	if err != nil {
		t.Fatalf("ask permission: %v", err)
	}
	resultRaw, ok := resp["result"].(json.RawMessage)
	if !ok {
		t.Fatalf("permission response has no result: %v", resp)
	}
	var result map[string]any
	if err := json.Unmarshal(resultRaw, &result); err != nil {
		t.Fatalf("decode permission result: %v", err)
	}
	outcome, _ := result["outcome"].(map[string]any)
	if outcome["outcome"] != PermissionOutcomeChosen || outcome["optionId"] != "allow-once" {
		t.Fatalf("outcome = %v, want selected/allow-once", outcome)
	}
}

func TestClientAnswersFilesystemRequests(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	client, agent := newFakeAgent(t, nil)
	client.SetReverseHandler(DefaultReverseHandler(LocalFileSystem{Root: root}, AutoApprovePermission))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := agent.ask(ctx, "fs/read_text_file", map[string]any{"path": "a.txt"})
	if err != nil {
		t.Fatalf("ask read: %v", err)
	}
	resultRaw, _ := resp["result"].(json.RawMessage)
	var result map[string]any
	if err := json.Unmarshal(resultRaw, &result); err != nil {
		t.Fatalf("decode read result: %v", err)
	}
	if result["content"] != "hello" {
		t.Fatalf("content = %v, want hello", result["content"])
	}

	writeResp, err := agent.ask(ctx, "fs/write_text_file", map[string]any{"path": "b.txt", "content": "written"})
	if err != nil {
		t.Fatalf("ask write: %v", err)
	}
	if _, ok := writeResp["error"]; ok {
		t.Fatalf("write refused: %v", writeResp["error"])
	}
	data, err := os.ReadFile(filepath.Join(root, "b.txt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "written" {
		t.Fatalf("content = %q, want written", string(data))
	}
}

func TestDefaultReverseHandlerRefusesEscapeAndDenies(t *testing.T) {
	root := t.TempDir()
	fs := LocalFileSystem{Root: root}
	handler := DefaultReverseHandler(fs, DenyPermission)

	// A path escaping the workspace root must be refused.
	_, rpcErr := handler(Request{Method: "fs/read_text_file", Params: json.RawMessage("{\"path\":\"../secret.txt\"}")})
	if rpcErr == nil {
		t.Fatal("expected refusal for path outside workspace root")
	}

	// Permission refusal answers with the cancelled outcome.
	result, rpcErr := handler(Request{Method: "session/request_permission", Params: json.RawMessage("{\"toolName\":\"bash\",\"options\":[]}")})
	if rpcErr != nil {
		t.Fatalf("permission rpc error: %v", rpcErr)
	}
	outcome, _ := result.(map[string]any)
	inner, _ := outcome["outcome"].(map[string]any)
	if inner["outcome"] != PermissionOutcomeRefused {
		t.Fatalf("outcome = %v, want %s", inner["outcome"], PermissionOutcomeRefused)
	}
}

// fs/read_text_file honours the 1-based line and limit window of the ACP
// spec instead of always returning the whole file.
func TestClientReadTextFileAppliesLineLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "lines.txt"), []byte("l1\nl2\nl3\nl4\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	client, agent := newFakeAgent(t, nil)
	client.SetReverseHandler(DefaultReverseHandler(LocalFileSystem{Root: root}, AutoApprovePermission))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	readContent := func(params map[string]any) string {
		t.Helper()
		resp, err := agent.ask(ctx, "fs/read_text_file", params)
		if err != nil {
			t.Fatalf("ask read: %v", err)
		}
		if _, ok := resp["error"]; ok {
			t.Fatalf("read refused: %v", resp["error"])
		}
		resultRaw, _ := resp["result"].(json.RawMessage)
		var result map[string]any
		if err := json.Unmarshal(resultRaw, &result); err != nil {
			t.Fatalf("decode read result: %v", err)
		}
		content, _ := result["content"].(string)
		return content
	}

	if got := readContent(map[string]any{"path": "lines.txt", "line": 2, "limit": 2}); got != "l2\nl3" {
		t.Fatalf("line=2 limit=2 content = %q, want %q", got, "l2\nl3")
	}
	if got := readContent(map[string]any{"path": "lines.txt", "line": 3}); got != "l3\nl4\n" {
		t.Fatalf("line=3 content = %q, want %q", got, "l3\nl4\n")
	}
	if got := readContent(map[string]any{"path": "lines.txt", "line": 99}); got != "" {
		t.Fatalf("line beyond EOF content = %q, want empty", got)
	}
}

// An agent error must keep its typed RPCError across the client error path,
// so callers can inspect the JSON-RPC code instead of parsing text.
func TestClientPreservesTypedRPCError(t *testing.T) {
	clientSide, agentSide := net.Pipe()
	defer agentSide.Close()
	go func() {
		scanner := bufio.NewScanner(agentSide)
		for scanner.Scan() {
			var env map[string]json.RawMessage
			if json.Unmarshal(scanner.Bytes(), &env) != nil {
				continue
			}
			id, hasID := env["id"]
			if !hasID {
				continue
			}
			line, _ := encodeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage(id),
				"error":   map[string]any{"code": -32000, "message": "session refused"},
			})
			_, _ = agentSide.Write(line)
		}
	}()
	client := NewClient(clientSide, clientSide)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.SessionNew(ctx, "/tmp/work", nil)
	if err == nil {
		t.Fatal("expected an RPC error")
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("err = %T (%v), want *RPCError", err, err)
	}
	if rpcErr.Code != -32000 || rpcErr.Message != "session refused" {
		t.Fatalf("rpc error = %+v, want code -32000 message %q", rpcErr, "session refused")
	}
}
