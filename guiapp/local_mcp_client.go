package guiapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// LocalMCPClient manages a single local (stdio) MCP server process.
// It launches the command, communicates via JSON-RPC 2.0 over stdin/stdout,
// and provides tool discovery and invocation.
type LocalMCPClient struct {
	entry     corelib.LocalMCPServerEntry
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	mu        sync.Mutex   // serializes writes to stdin; responses are routed by id
	stateMu   sync.RWMutex // guards running, tools
	pendingMu sync.Mutex
	pending   map[int64]chan localMCPPendingResponse
	nextID    atomic.Int64
	tools     []MCPToolView
	running   bool
	cancel    context.CancelFunc
}

type localMCPPendingResponse struct {
	result json.RawMessage
	err    error
}

// jsonRPCRequest is a JSON-RPC 2.0 request.
type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      int64       `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params,omitempty"`
}

// jsonRPCResponse is a JSON-RPC 2.0 response.
type jsonRPCResponse struct {
	JSONRPC string                        `json:"jsonrpc"`
	ID      int64                         `json:"id"`
	Result  json.RawMessage               `json:"result,omitempty"`
	Error   *mcputil.JSONRPCProtocolError `json:"error,omitempty"`
}

// NewLocalMCPClient creates a client for the given local MCP server entry.
func NewLocalMCPClient(entry corelib.LocalMCPServerEntry) *LocalMCPClient {
	return &LocalMCPClient{entry: entry}
}

// errLocalMCPSpawnSuppressedUnderTest stops a `go test` binary from launching
// arbitrary local MCP server commands. Tests that exercise the real process
// path re-execute the test binary itself through the GO_WANT_HELPER_PROCESS
// pattern (see newHelperLocalMCPServerEntry); anything else (npx, node, ...)
// may download packages or stall for minutes in the initialize/discovery
// handshake and wedge the whole suite.
var errLocalMCPSpawnSuppressedUnderTest = errors.New("local MCP spawn suppressed under go test")

// errLocalMCPPolicyRejected marks a spawn rejected by the shared MCP policy
// (spawn target / argv / env). Retrying cannot change the verdict, so Start
// returns it immediately instead of sleeping through the retry budget.
var errLocalMCPPolicyRejected = errors.New("local MCP spawn rejected by policy")

func localMCPSpawnSuppressedUnderTest(entry corelib.LocalMCPServerEntry) error {
	if !testing.Testing() || localMCPCommandIsSelfReexec(entry) {
		return nil
	}
	return fmt.Errorf("%w: %q", errLocalMCPSpawnSuppressedUnderTest, entry.Command)
}

// localMCPCommandIsSelfReexec reports whether the entry would re-execute the
// current test binary as a helper process — the only spawn a test binary may
// legitimately perform. Recognized forms: the GO_WANT_HELPER_PROCESS marker
// (newHelperLocalMCPServerEntry) or a command that resolves to the test
// binary itself (MaClawSrv's os.Args[0] helper entries).
func localMCPCommandIsSelfReexec(entry corelib.LocalMCPServerEntry) bool {
	if entry.Env["GO_WANT_HELPER_PROCESS"] == "1" {
		return true
	}
	if !filepath.IsAbs(entry.Command) {
		return false
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		return false
	}
	cmd, self := filepath.Clean(entry.Command), filepath.Clean(self)
	if cmd == self {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(cmd, self)
}

// startMaxRetries is the number of attempts to launch and initialize an MCP
// server before giving up. Some servers need a moment to become ready, so
// retrying a few times avoids the "works manually but not on auto-start" issue.
const startMaxRetries = 3

// startRetryBaseDelay is the initial backoff between retry attempts.
const startRetryBaseDelay = 2 * time.Second

// Start launches the child process and performs the MCP initialize handshake.
// It retries up to startMaxRetries times with exponential backoff when the
// process starts but the initialize handshake fails (e.g. server not ready).
func (c *LocalMCPClient) Start(ctx context.Context) error {
	var lastErr error
	for attempt := 1; attempt <= startMaxRetries; attempt++ {
		lastErr = c.tryStart(ctx)
		if lastErr == nil {
			if attempt > 1 {
				log.Printf("[LocalMCP] %s started successfully on attempt %d", c.entry.Name, attempt)
			}
			return nil
		}
		if errors.Is(lastErr, errLocalMCPSpawnSuppressedUnderTest) || errors.Is(lastErr, errLocalMCPPolicyRejected) {
			return lastErr
		}

		log.Printf("[LocalMCP] %s start attempt %d/%d failed: %v", c.entry.Name, attempt, startMaxRetries, lastErr)

		if attempt < startMaxRetries {
			delay := startRetryBaseDelay * time.Duration(attempt)
			select {
			case <-ctx.Done():
				return fmt.Errorf("context cancelled during retry: %w", ctx.Err())
			case <-time.After(delay):
			}
		}
	}
	return fmt.Errorf("failed after %d attempts: %w", startMaxRetries, lastErr)
}

// tryStart performs a single attempt to launch the process and complete the
// MCP initialize handshake. On failure it cleans up so the next attempt
// starts fresh.
func (c *LocalMCPClient) tryStart(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.stateMu.Lock()
	if c.running {
		c.stateMu.Unlock()
		return nil
	}
	if err := localMCPSpawnSuppressedUnderTest(c.entry); err != nil {
		c.stateMu.Unlock()
		return err
	}
	// Single spawn chokepoint for every local MCP path (startup sync, on-demand
	// tool call, readiness reconcile, UI start): re-check the resolved binary
	// target and argv/env immediately before spawning, even if the config was
	// written before the policy tightened.
	if err := mcputil.ValidateSpawnTarget(c.entry.Command); err != nil {
		c.stateMu.Unlock()
		return fmt.Errorf("%w: %v", errLocalMCPPolicyRejected, err)
	}
	if _, err := mcputil.ValidateCommandArgs(c.entry.Args); err != nil {
		c.stateMu.Unlock()
		return fmt.Errorf("%w: %v", errLocalMCPPolicyRejected, err)
	}
	if _, err := mcputil.ValidateEnv(c.entry.Env); err != nil {
		c.stateMu.Unlock()
		return fmt.Errorf("%w: %v", errLocalMCPPolicyRejected, err)
	}

	childCtx, cancel := context.WithCancel(ctx)

	// LookPath only sees the PATH from process launch. uv/npx installers
	// write the new directory into the logon Path, so a bare "uvx" is
	// resolved there and that directory is prepended for the child.
	bin, env := coretool.ProgramCommand(c.entry.Command, os.Environ(), c.entry.Env)
	cmd := exec.CommandContext(childCtx, bin, c.entry.Args...)
	coretool.NoteMissingProgram(cmd, c.entry.Command)
	coretool.PrepareCommandForTreeKill(cmd)
	cmd.Cancel = func() error {
		coretool.TerminateCommandTree(cmd)
		return nil
	}
	cmd.Env = env

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		c.stateMu.Unlock()
		cancel()
		return fmt.Errorf("stdin pipe: %w", err)
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		c.stateMu.Unlock()
		cancel()
		return fmt.Errorf("stdout pipe: %w", err)
	}

	hideCommandWindow(cmd)

	if err := cmd.Start(); err != nil {
		c.stateMu.Unlock()
		cancel()
		return fmt.Errorf("start command %q: %w", c.entry.Command, err)
	}
	c.cmd = cmd
	c.stdin = stdinPipe
	c.stdout = bufio.NewReaderSize(stdoutPipe, 256*1024)
	c.cancel = cancel
	c.pending = make(map[int64]chan localMCPPendingResponse)
	c.running = true
	c.stateMu.Unlock()

	// Monitor process exit in background to update running state.
	go c.watchProcess()
	go c.readLoop()

	// Perform MCP initialize handshake.
	if err := c.initializeContext(ctx); err != nil {
		c.Stop()
		return fmt.Errorf("MCP initialize: %w", err)
	}

	return nil
}

// watchProcess waits for the child process to exit and marks the client
// as not running. This prevents stale "running" state when a process crashes.
func (c *LocalMCPClient) watchProcess() {
	if c.cmd == nil {
		return
	}
	err := c.cmd.Wait()
	if err != nil {
		log.Printf("[LocalMCP] process %s exited: %v", c.entry.Name, err)
	}
	c.stateMu.Lock()
	c.running = false
	c.stateMu.Unlock()
	c.failPending(fmt.Errorf("process exited: %v", err))
}

func (c *LocalMCPClient) readLoop() {
	for {
		c.stateMu.RLock()
		alive := c.running
		reader := c.stdout
		c.stateMu.RUnlock()
		if !alive || reader == nil {
			return
		}

		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			c.stateMu.Lock()
			if c.running {
				c.running = false
			}
			c.stateMu.Unlock()
			c.failPending(fmt.Errorf("read response: %w", readErr))
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}
		if resp.ID == 0 {
			continue
		}

		c.pendingMu.Lock()
		ch := c.pending[resp.ID]
		delete(c.pending, resp.ID)
		c.pendingMu.Unlock()
		if ch == nil {
			continue
		}
		if resp.Error != nil {
			ch <- localMCPPendingResponse{err: resp.Error}
		} else {
			ch <- localMCPPendingResponse{result: resp.Result}
		}
	}
}

func (c *LocalMCPClient) failPending(err error) {
	if err == nil {
		err = fmt.Errorf("local MCP client stopped")
	}
	c.pendingMu.Lock()
	pending := c.pending
	c.pending = make(map[int64]chan localMCPPendingResponse)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		ch <- localMCPPendingResponse{err: err}
	}
}

// initialize sends the MCP initialize request and initialized notification.
func (c *LocalMCPClient) initialize() error {
	return c.initializeContext(context.Background())
}

// initializeContext performs the handshake while honoring the caller's
// cancellation. Startup callers use the manager lifetime context so a
// foreground config transaction can stop an in-flight handshake promptly.
func (c *LocalMCPClient) initializeContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	initParams := map[string]interface{}{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]interface{}{},
		"clientInfo": map[string]interface{}{
			"name":    "maclaw",
			"version": "1.0.0",
		},
	}

	_, err := c.sendRequestContext(ctx, "initialize", initParams)
	if err != nil {
		return err
	}

	// Send initialized notification (no id, no response expected).
	if err := ctx.Err(); err != nil {
		return err
	}
	notification := map[string]interface{}{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}
	data, _ := json.Marshal(notification)
	data = append(data, '\n')

	c.mu.Lock()
	_, writeErr := c.stdin.Write(data)
	c.mu.Unlock()
	if writeErr != nil {
		return fmt.Errorf("send initialized notification: %w", writeErr)
	}

	return nil
}

// sendRequest sends a JSON-RPC request and waits for its matching response.
// Writes are serialized so JSON lines do not interleave. Responses are routed
// by request id in readLoop, allowing concurrent calls to the same MCP server.
func (c *LocalMCPClient) sendRequest(method string, params interface{}) (json.RawMessage, error) {
	return c.sendRequestContext(context.Background(), method, params)
}

// sendRequestContext is the cancellation-aware JSON-RPC boundary. The
// historical sendRequest wrapper remains for ordinary tool calls, while
// startup/discovery transactions pass their request context through here.
func (c *LocalMCPClient) sendRequestContext(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.stateMu.RLock()
	if !c.running {
		c.stateMu.RUnlock()
		return nil, fmt.Errorf("client not running")
	}
	c.stateMu.RUnlock()

	id := c.nextID.Add(1)
	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}

	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	data = append(data, '\n')

	responseC := make(chan localMCPPendingResponse, 1)
	c.pendingMu.Lock()
	if c.pending == nil {
		c.pending = make(map[int64]chan localMCPPendingResponse)
	}
	c.pending[id] = responseC
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	c.mu.Lock()
	_, err = c.stdin.Write(data)
	c.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}

	select {
	case resp := <-responseC:
		if resp.err != nil {
			return nil, resp.err
		}
		return resp.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("timeout waiting for response to %s", method)
	}
}

// DiscoverTools calls tools/list and caches the result.
func (c *LocalMCPClient) DiscoverTools() ([]MCPToolView, error) {
	return c.discoverToolsContext(context.Background())
}

// DiscoverToolsContext is the cancellation-aware tools/list boundary used by
// managed runtime synchronization.
func (c *LocalMCPClient) DiscoverToolsContext(ctx context.Context) ([]MCPToolView, error) {
	return c.discoverToolsContext(ctx)
}

func (c *LocalMCPClient) discoverToolsContext(ctx context.Context) ([]MCPToolView, error) {
	result, err := c.sendRequestContext(ctx, "tools/list", map[string]interface{}{})
	if err != nil {
		return nil, err
	}

	var listResult struct {
		Tools []struct {
			Name        string                 `json:"name"`
			Description string                 `json:"description"`
			InputSchema map[string]interface{} `json:"inputSchema"`
			Annotations *struct {
				ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
				DestructiveHint *bool `json:"destructiveHint,omitempty"`
			} `json:"annotations,omitempty"`
			XCapabilities []string `json:"x_capabilities,omitempty"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(result, &listResult); err != nil {
		return nil, fmt.Errorf("parse tools/list result: %w", err)
	}

	tools := make([]MCPToolView, len(listResult.Tools))
	for i, t := range listResult.Tools {
		view := MCPToolView{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		}
		if t.Annotations != nil {
			view.Annotations = &agentservice.MCPToolAnnotations{
				ReadOnlyHint:    t.Annotations.ReadOnlyHint,
				DestructiveHint: t.Annotations.DestructiveHint,
			}
		}
		for _, c := range t.XCapabilities {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			view.DeclaredCapabilities = append(view.DeclaredCapabilities, coretool.CapabilityID(c))
		}
		tools[i] = view
	}

	c.stateMu.Lock()
	c.tools = tools
	c.stateMu.Unlock()

	return tools, nil
}

// CallTool invokes a tool on the local MCP server.
func (c *LocalMCPClient) CallTool(toolName string, args map[string]interface{}) (string, error) {
	if args == nil {
		args = map[string]interface{}{}
	}
	params := map[string]interface{}{
		"name":      toolName,
		"arguments": args,
	}

	result, err := c.sendRequest("tools/call", params)
	if err != nil {
		// A JSON-RPC error object is the server's finished rejection of this
		// tools/call. Surface it as ToolCallError so the semantic executor
		// records mcp_tool_error. A timeout or a dead process stays a
		// transport error.
		if toolErr, ok := mcputil.JSONRPCToolCallError(err); ok {
			return "", toolErr
		}
		return "", err
	}

	return string(result), nil
}

// GetTools returns the cached tool list.
func (c *LocalMCPClient) GetTools() []MCPToolView {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.tools
}

// IsRunning returns whether the process is alive.
func (c *LocalMCPClient) IsRunning() bool {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.running
}

// Stop terminates the child process.
func (c *LocalMCPClient) Stop() {
	c.stateMu.Lock()
	wasRunning := c.running
	c.running = false
	c.stateMu.Unlock()
	c.failPending(fmt.Errorf("local MCP client stopped"))

	if !wasRunning {
		return
	}

	if c.cancel != nil {
		c.cancel()
	}
	if c.stdin != nil {
		c.stdin.Close()
	}
	// Kill the process; don't call Wait() here because watchProcess
	// already does that. Killing is idempotent.
	if c.cmd != nil && c.cmd.Process != nil {
		coretool.TerminateCommandTree(c.cmd)
	}
}
