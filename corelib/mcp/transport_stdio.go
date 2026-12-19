package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	// DefaultStdioCallTimeout bounds one stdio JSON-RPC request that carries
	// no Request.Timeout and has no earlier context deadline.
	DefaultStdioCallTimeout = 30 * time.Second
	// DefaultStdioGracePeriod is how long Close waits after closing the
	// child's stdin for a graceful exit before terminating the process tree.
	DefaultStdioGracePeriod = 2 * time.Second
	// DefaultStdioTreeKillWait is how long Close waits for the process to be
	// reaped after asking the process tree to terminate.
	DefaultStdioTreeKillWait = 5 * time.Second
	// DefaultStdioStderrBytes caps the bounded stderr ring buffer.
	DefaultStdioStderrBytes = 64 * 1024
	// DefaultStdioResponseBytes bounds one stdout JSON-RPC line, matching the
	// HTTP client's response body cap, so a misbehaving server cannot make the
	// stdout reader allocate without bound.
	DefaultStdioResponseBytes = 10 << 20
	// DefaultStdioWriteTimeout bounds one stdin write when the request context
	// has no earlier deadline. A write that cannot finish in time returns an
	// error; a partial write also stops the generation because the pipe's
	// JSON-RPC framing is no longer intact.
	DefaultStdioWriteTimeout = 5 * time.Second
	// stdioMaxPendingServerReplies bounds concurrent JSON-RPC error replies to
	// server-initiated requests so a flooding server cannot spawn unbounded
	// writer goroutines.
	stdioMaxPendingServerReplies = 16
	// stdioStderrDrainWindow bounds how long stderr already buffered in the
	// pipe may drain after the direct child exits before the pump's read end
	// is closed. Descendants left in the process group / job are terminated
	// right away, so this only matters for a descendant that escaped them.
	stdioStderrDrainWindow = 200 * time.Millisecond
)

var _ Transport = (*StdioTransport)(nil)

// StdioConfig configures a local (stdio) MCP server child process owned by
// StdioTransport. Hosts build it from their persisted local server entry; the
// MCP initialize/discovery handshake stays in the Client layer.
type StdioConfig struct {
	// Name identifies the server in errors and picks its dedicated default
	// working directory when WorkingDir is empty.
	Name    string
	Command string
	Args    []string
	Env     map[string]string
	// WorkingDir is the child process working directory. Empty selects a
	// dedicated directory under the MaClaw data directory, so MCP servers do
	// not inherit the host application's launch directory.
	WorkingDir string
	// BaseEnv is the parent environment ChildEnv filters. Nil uses
	// os.Environ().
	BaseEnv []string
	// CallTimeout bounds a RoundTrip that has no Request.Timeout and no
	// earlier context deadline. Zero uses DefaultStdioCallTimeout.
	CallTimeout time.Duration
	// GracePeriod is how long Close waits after closing stdin for a graceful
	// exit before terminating the process tree. Zero uses
	// DefaultStdioGracePeriod.
	GracePeriod time.Duration
	// StderrLimit is the size of the bounded stderr ring buffer. Zero uses
	// DefaultStdioStderrBytes; a negative value disables capture.
	StderrLimit int
	// ResponseLineLimit bounds one stdout JSON-RPC line. Zero or negative uses
	// DefaultStdioResponseBytes. A line over the bound fails pending requests
	// and terminates the process tree unless Close is already draining it.
	ResponseLineLimit int
}

type stdioPendingResponse struct {
	result json.RawMessage
	err    error
}

type stdioPendingRequest struct {
	ch          chan stdioPendingResponse
	progressKey string
	onProgress  func(ProgressNotification)

	// progressMu serializes progress callbacks with request completion so a
	// callback already running when the request ends finishes before
	// RoundTrip returns and no callback starts after it.
	progressMu sync.Mutex
	done       bool
}

// deliverProgress runs onProgress unless the request already completed. It
// holds progressMu across the callback so RoundTrip can wait for an in-flight
// callback in finishProgress before returning.
func (p *stdioPendingRequest) deliverProgress(note ProgressNotification) {
	if p == nil || p.onProgress == nil {
		return
	}
	p.progressMu.Lock()
	defer p.progressMu.Unlock()
	if p.done {
		return
	}
	p.onProgress(note)
}

// finishProgress waits for any in-flight progress callback and rejects later
// deliveries. The caller must not hold pendingMu.
func (p *stdioPendingRequest) finishProgress() {
	if p == nil {
		return
	}
	p.progressMu.Lock()
	p.done = true
	p.progressMu.Unlock()
}

type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// StdioTransport runs one local MCP server child process over newline-delimited
// JSON-RPC on stdin/stdout. It implements Transport plus process lifecycle:
//   - every spawn gets a generation so a late read-loop/watch-process exit from
//     an older attempt cannot clobber a replacement process or fail its
//     pending requests;
//   - concurrent requests are routed by JSON-RPC id through a pending map and
//     a single stdout reader, so out-of-order replies and per-call timeouts do
//     not serialize callers or block the reader;
//   - stderr is copied into a bounded per-generation ring buffer (StderrTail)
//     by a pump owned by the transport rather than by os/exec, so a descendant
//     holding the inherited stderr pipe cannot block Cmd.Wait; after the direct
//     child exits, remaining descendants are terminated (Windows Job close,
//     Unix process-group kill);
//   - stdin writes honor the request context and DefaultStdioWriteTimeout;
//     a partial timed-out write stops the generation instead of leaving a
//     truncated JSON-RPC line in the pipe;
//   - server-initiated JSON-RPC requests (a method plus an id) receive a
//     -32601 error reply; progress notifications are routed by token to the
//     matching in-flight request and other notifications are ignored;
//   - Close closes stdin first and waits GracePeriod for a graceful exit,
//     then terminates the whole process tree and reaps it (on Windows the
//     child is tracked in a Job Object from before it runs, so descendants
//     that outlive the direct child are still terminated).
type StdioTransport struct {
	cfg StdioConfig

	lifecycleMu sync.Mutex // serializes Start and Close
	writeMu     sync.Mutex // serializes writes to stdin

	stateMu       sync.RWMutex
	running       bool
	closing       bool
	generation    uint64
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	exitDone      chan struct{}
	exitErr       error
	processExited bool
	workDir       string
	stderr        *stderrRing
	tree          *stdioProcessTree

	pendingMu sync.Mutex
	pending   map[int64]*stdioPendingRequest
	nextID    atomic.Int64
	replySem  chan struct{}
}

// NewStdioTransport builds a transport for config without starting a process.
func NewStdioTransport(config StdioConfig) *StdioTransport {
	config.Args = append([]string(nil), config.Args...)
	if config.Env != nil {
		env := make(map[string]string, len(config.Env))
		for k, v := range config.Env {
			env[k] = v
		}
		config.Env = env
	}
	if config.BaseEnv != nil {
		config.BaseEnv = append([]string(nil), config.BaseEnv...)
	}
	return &StdioTransport{
		cfg:      config,
		stderr:   newStderrRing(effectiveStdioStderrLimit(config.StderrLimit)),
		replySem: make(chan struct{}, stdioMaxPendingServerReplies),
	}
}

// Start validates the spawn target, argv and env with the shared policy,
// resolves the child environment through ChildEnv and coretool.ProgramCommand
// (logon-Path resolution included), then starts the child process with the
// configured working directory. ctx bounds only the Start call: the process
// lifetime is owned by Close, not by the caller's startup context.
//
// Start is idempotent while the process is running. After a crash or Close it
// starts a new generation.
func (t *StdioTransport) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	t.lifecycleMu.Lock()
	defer t.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	t.stateMu.RLock()
	running := t.running
	oldStdin := t.stdin
	t.stateMu.RUnlock()
	if running {
		return nil
	}
	if oldStdin != nil {
		_ = oldStdin.Close()
	}

	cfg := t.cfg
	label := stdioLabel(cfg)
	command := strings.TrimSpace(cfg.Command)
	if err := ValidateCommandSyntax(command); err != nil {
		return fmt.Errorf("stdio MCP %q: invalid command: %w", label, err)
	}
	if _, err := ValidateCommandArgs(cfg.Args); err != nil {
		return fmt.Errorf("stdio MCP %q: invalid args: %w", label, err)
	}
	if _, err := ValidateEnv(cfg.Env); err != nil {
		return fmt.Errorf("stdio MCP %q: invalid env: %w", label, err)
	}
	workDir, err := resolveStdioWorkingDir(cfg)
	if err != nil {
		return fmt.Errorf("stdio MCP %q: %w", label, err)
	}
	resolved := resolveStdioCommand(command, workDir)
	if err := ValidateSpawnTarget(resolved); err != nil {
		return fmt.Errorf("stdio MCP %q: command rejected: %w", label, err)
	}

	baseEnv := cfg.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	bin, env := coretool.ProgramCommand(resolved, ChildEnv(baseEnv, cfg.Env), nil)
	cmd := exec.Command(bin, cfg.Args...)
	coretool.NoteMissingProgram(cmd, resolved)
	coretool.PrepareCommandForTreeKill(cmd)
	coretool.HideCommandWindow(cmd)
	prepareStdioProcessForStart(cmd)
	cmd.Dir = workDir
	cmd.Env = env

	// Each generation owns its stderr ring so a dying previous process cannot
	// write into the replacement's captured output. The ring is only published
	// once the process actually starts; a failed Start keeps the last
	// diagnostics readable.
	ring := newStderrRing(effectiveStdioStderrLimit(cfg.StderrLimit))
	lineLimit := effectiveStdioResponseLineLimit(cfg.ResponseLineLimit)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdio MCP %q: stdin pipe: %w", label, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdio MCP %q: stdout pipe: %w", label, err)
	}
	// stderr is copied by our own pump instead of assigning the ring writer
	// directly: os/exec would then create a copy goroutine that Cmd.Wait
	// awaits, so a grandchild holding the inherited stderr pipe could block
	// process-exit detection on Unix. Passing an *os.File gives the child the
	// descriptor directly; the parent closes its own copy right after Start.
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("stdio MCP %q: stderr pipe: %w", label, err)
	}
	cmd.Stderr = stderrWrite
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderrRead.Close()
		_ = stderrWrite.Close()
		return fmt.Errorf("stdio MCP %q: start command %q: %w", label, command, err)
	}
	// Start does not close a caller-provided *os.File (exec.writerDescriptor
	// returns it as-is), so the parent's write end must be closed here for the
	// pump to see EOF once the child and its descendants close theirs.
	_ = stderrWrite.Close()
	tree, err := attachStdioProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderrRead.Close()
		return fmt.Errorf("stdio MCP %q: %w", label, err)
	}
	pump := startStdioStderrPump(ring, stderrRead)

	done := make(chan struct{})
	gen := t.beginGeneration(cmd, stdin, workDir, done, ring, tree)
	go t.watchProcess(gen, cmd, done, pump)
	go t.readLoop(gen, stdout, lineLimit)
	return nil
}

func (t *StdioTransport) beginGeneration(cmd *exec.Cmd, stdin io.WriteCloser, workDir string, done chan struct{}, ring *stderrRing, tree *stdioProcessTree) uint64 {
	t.stateMu.Lock()
	t.generation++
	gen := t.generation
	oldTree := t.tree
	t.cmd = cmd
	t.stdin = stdin
	t.exitDone = done
	t.exitErr = nil
	t.workDir = workDir
	t.stderr = ring
	t.tree = tree
	t.running = true
	t.closing = false
	t.processExited = false
	pending := t.takeStdioPendingLocked()
	t.stateMu.Unlock()
	oldTree.close()
	if len(pending) > 0 {
		failStdioPending(pending, errors.New("stdio MCP: replaced by a new process"))
	}
	return gen
}

// stdioStderrPump copies one generation's stderr pipe into its ring outside
// os/exec. Cmd.Wait therefore never waits for stderr EOF, so a descendant
// that inherited the stderr pipe cannot block process-exit detection.
type stdioStderrPump struct {
	reader *os.File
	done   chan struct{}
}

func startStdioStderrPump(dst io.Writer, reader *os.File) *stdioStderrPump {
	p := &stdioStderrPump{reader: reader, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		_, _ = io.Copy(dst, reader)
		_ = reader.Close()
	}()
	return p
}

// drainAndStop lets bytes already buffered in the pipe reach the ring for a
// short window, then closes our read end so a descendant that still holds the
// write end cannot keep the pump (and its descriptor) alive. It never blocks
// indefinitely: closing a pipe read end does not reliably wake a blocked Read
// on Windows, and by the time this runs the direct child is already reaped.
func (p *stdioStderrPump) drainAndStop(window time.Duration) {
	if p == nil || p.reader == nil {
		return
	}
	if window > 0 {
		timer := time.NewTimer(window)
		defer timer.Stop()
		select {
		case <-p.done:
			return
		case <-timer.C:
		}
	}
	_ = p.reader.Close()
	select {
	case <-p.done:
	case <-time.After(50 * time.Millisecond):
	}
}

func (t *StdioTransport) watchProcess(gen uint64, cmd *exec.Cmd, done chan struct{}, pump *stdioStderrPump) {
	err := cmd.Wait()
	t.finishProcess(gen, cmd, err)
	close(done)
	// The pump owns stderr capture only; its final drain must not delay Close.
	pump.drainAndStop(stdioStderrDrainWindow)
}

func (t *StdioTransport) finishProcess(gen uint64, cmd *exec.Cmd, err error) {
	t.stateMu.Lock()
	if t.generation != gen {
		t.stateMu.Unlock()
		return
	}
	t.running = false
	t.processExited = true
	t.exitErr = err
	tree := t.tree
	t.tree = nil
	pending := t.takeStdioPendingLocked()
	t.stateMu.Unlock()
	// The direct child is gone, but descendants may still be in its process
	// group or job. Windows terminates the job when its handle closes below;
	// Unix kills the remaining process group explicitly.
	reapStdioDescendantsOnExit(cmd, tree)
	tree.close()
	if len(pending) == 0 {
		return
	}
	if err != nil {
		failStdioPending(pending, fmt.Errorf("stdio MCP process exited: %w", err))
		return
	}
	failStdioPending(pending, errors.New("stdio MCP process exited"))
}

func (t *StdioTransport) readLoop(gen uint64, stdout io.Reader, lineLimit int) {
	reader := bufio.NewReaderSize(stdout, 256*1024)
	for {
		line, err := readStdioLine(reader, lineLimit)
		if err != nil {
			t.handleReadError(gen, err)
			return
		}
		if line == "" {
			continue
		}
		t.dispatchLine(gen, line)
	}
}

// readStdioLine reads one newline-delimited JSON-RPC line while bounding the
// accumulated bytes. bufio.Reader.ReadString would grow without limit when a
// server never sends a newline; ReadSlice plus ErrBufferFull lets us stop at
// limit and let the caller fail pending requests and terminate the process.
func readStdioLine(reader *bufio.Reader, limit int) (string, error) {
	if limit <= 0 {
		limit = DefaultStdioResponseBytes
	}
	var buf []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > 0 {
			if len(buf)+len(frag) > limit {
				return "", fmt.Errorf("response line exceeded %d bytes", limit)
			}
			buf = append(buf, frag...)
		}
		if err == nil {
			return strings.TrimSpace(string(buf)), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return "", err
	}
}

func (t *StdioTransport) dispatchLine(gen uint64, line string) {
	t.stateMu.RLock()
	sameGen := t.generation == gen
	t.stateMu.RUnlock()
	if !sameGen {
		return
	}
	var msg struct {
		JSONRPC string                `json:"jsonrpc"`
		ID      json.RawMessage       `json:"id"`
		Method  string                `json:"method"`
		Params  json.RawMessage       `json:"params"`
		Result  json.RawMessage       `json:"result"`
		Error   *JSONRPCProtocolError `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	if method := strings.TrimSpace(msg.Method); method != "" {
		// A message with a method is a notification or a server-initiated
		// request. Notifications expect no reply; a request carrying a
		// non-null id must get a JSON-RPC error instead of silence, because
		// this client advertises no sampling/roots capability.
		if isJSONRPCNonNullID(msg.ID) {
			go t.replyUnsupportedServerRequest(gen, msg.ID, method)
			return
		}
		if method == mcpProgressMethod {
			t.dispatchProgressNotification(msg.Params)
		}
		return
	}
	var id int64
	if len(msg.ID) == 0 || json.Unmarshal(msg.ID, &id) != nil || id == 0 {
		return
	}
	t.pendingMu.Lock()
	pending := t.pending[id]
	if pending == nil || pending.ch == nil {
		t.pendingMu.Unlock()
		return
	}
	delete(t.pending, id)
	var resp stdioPendingResponse
	if msg.Error != nil {
		resp.err = msg.Error
	} else {
		resp.result = msg.Result
	}
	// Deliver into the buffered channel before releasing pendingMu so a
	// waiter that sees the entry removed by a deadline can still receive the
	// completed response instead of racing an empty channel.
	select {
	case pending.ch <- resp:
	default:
	}
	t.pendingMu.Unlock()
}

// dispatchProgressNotification routes one notifications/progress payload to
// every in-flight request that advertised the same progress token. Unknown or
// malformed tokens are ignored as required by MCP.
func (t *StdioTransport) dispatchProgressNotification(params json.RawMessage) {
	note, ok := parseProgressNotification(params)
	if !ok {
		return
	}
	key, ok := progressTokenKey(note.ProgressToken)
	if !ok {
		return
	}
	t.pendingMu.Lock()
	var targets []*stdioPendingRequest
	for _, pending := range t.pending {
		if pending != nil && pending.onProgress != nil && pending.progressKey == key {
			targets = append(targets, pending)
		}
	}
	t.pendingMu.Unlock()
	for _, pending := range targets {
		pending.deliverProgress(note)
	}
}

func isJSONRPCNonNullID(raw json.RawMessage) bool {
	id := strings.TrimSpace(string(raw))
	return id != "" && id != "null"
}

// replyUnsupportedServerRequest answers a server-initiated JSON-RPC request
// (sampling/roots/elicitation are not advertised as client capabilities) with
// a method-not-found error so the server is not left waiting for a response.
func (t *StdioTransport) replyUnsupportedServerRequest(gen uint64, id json.RawMessage, method string) {
	t.stateMu.RLock()
	running := t.running
	closing := t.closing
	sameGen := t.generation == gen
	stdin := t.stdin
	t.stateMu.RUnlock()
	if !running || closing || !sameGen || stdin == nil {
		return
	}
	if t.replySem != nil {
		select {
		case t.replySem <- struct{}{}:
			defer func() { <-t.replySem }()
		default:
			return
		}
	}
	body, err := json.Marshal(struct {
		JSONRPC string                `json:"jsonrpc"`
		ID      json.RawMessage       `json:"id"`
		Error   *JSONRPCProtocolError `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      append(json.RawMessage(nil), id...),
		Error: &JSONRPCProtocolError{
			Code:    -32601,
			Message: "method not supported by client: " + method,
		},
	})
	if err != nil {
		return
	}
	body = append(body, '\n')
	ctx, cancel := context.WithTimeout(context.Background(), DefaultStdioWriteTimeout)
	defer cancel()
	_ = t.writeLine(ctx, gen, stdin, body)
}

// handleReadError handles stdout closure for one generation. A stale reader
// from a replaced process is ignored; the live generation clears running,
// fails pending requests and, unless Close is already draining the process,
// terminates the process tree so a server that closed stdout cannot linger as
// an orphan.
func (t *StdioTransport) handleReadError(gen uint64, readErr error) {
	t.stateMu.Lock()
	if t.generation != gen {
		t.stateMu.Unlock()
		return
	}
	t.running = false
	closing := t.closing
	cmd := t.cmd
	tree := t.tree
	pending := t.takeStdioPendingLocked()
	t.stateMu.Unlock()
	if !closing && cmd != nil {
		terminateStdioTree(cmd, tree)
	}
	if len(pending) > 0 {
		failStdioPending(pending, fmt.Errorf("stdio MCP read response: %w", readErr))
	}
}

// RoundTrip sends one JSON-RPC request and waits for the response with the
// same id. The wait is bounded by the earliest of the request context
// deadline, Request.Timeout and the transport's CallTimeout; a timeout only
// fails this request, leaving the process and other pending calls intact.
func (t *StdioTransport) RoundTrip(ctx context.Context, req Request) (Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	method := strings.TrimSpace(req.Method)
	if method == "" {
		return Response{}, errors.New("stdio MCP request method is required")
	}
	t.stateMu.RLock()
	running := t.running
	stdin := t.stdin
	gen := t.generation
	t.stateMu.RUnlock()
	if !running || stdin == nil {
		return Response{}, errors.New("stdio MCP transport is not running")
	}

	id := t.nextID.Add(1)
	body, err := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: req.Params})
	if err != nil {
		return Response{}, fmt.Errorf("stdio MCP encode request: %w", err)
	}
	body = append(body, '\n')

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = t.cfg.CallTimeout
	}
	if timeout <= 0 {
		timeout = DefaultStdioCallTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	progressKey := ""
	if req.OnProgress != nil {
		if key, ok := progressTokenKey(req.ProgressToken); ok {
			progressKey = key
		}
	}
	ch := make(chan stdioPendingResponse, 1)
	pending := &stdioPendingRequest{ch: ch, progressKey: progressKey, onProgress: req.OnProgress}
	t.pendingMu.Lock()
	if t.pending == nil {
		t.pending = make(map[int64]*stdioPendingRequest)
	}
	t.pending[id] = pending
	t.pendingMu.Unlock()
	defer func() {
		t.pendingMu.Lock()
		if cur, ok := t.pending[id]; ok && cur == pending {
			delete(t.pending, id)
		}
		t.pendingMu.Unlock()
		// Wait for any progress callback already running on the read path so
		// the caller never observes callbacks after RoundTrip returns.
		pending.finishProgress()
	}()

	// The write is bounded by the same waitCtx as the response wait, so a
	// Request.Timeout or CallTimeout smaller than DefaultStdioWriteTimeout
	// still bounds a blocked stdin write.
	if err := t.writeLine(waitCtx, gen, stdin, body); err != nil {
		return Response{}, fmt.Errorf("stdio MCP write %s: %w", method, err)
	}

	select {
	case resp := <-ch:
		if resp.err != nil {
			return Response{}, resp.err
		}
		return Response{Result: resp.result}, nil
	case <-waitCtx.Done():
		cancelled := false
		t.pendingMu.Lock()
		if cur, ok := t.pending[id]; ok && cur == pending {
			delete(t.pending, id)
			cancelled = true
		}
		t.pendingMu.Unlock()
		if !cancelled {
			// A response was routed just as the wait ended; prefer the
			// completed response if it is already buffered.
			select {
			case resp := <-ch:
				if resp.err != nil {
					return Response{}, resp.err
				}
				return Response{Result: resp.result}, nil
			default:
			}
		}
		if cancelled && method != "initialize" {
			reason := mcpCancelReason(ctx, "timeout")
			go t.notifyCancelled(gen, stdin, id, reason)
		}
		if err := ctx.Err(); err != nil {
			return Response{}, fmt.Errorf("stdio MCP request %s: %w", method, err)
		}
		return Response{}, fmt.Errorf("timeout waiting for response to %s after %s: %w", method, timeout, context.DeadlineExceeded)
	}
}

// notifyCancelled tells the server that an abandoned request (context
// cancellation or a transport timeout) will not be awaited. It is best effort:
// the caller has already returned, errors are ignored, and initialize is never
// cancelled.
func (t *StdioTransport) notifyCancelled(gen uint64, stdin io.WriteCloser, requestID int64, reason string) {
	t.stateMu.RLock()
	running := t.running
	closing := t.closing
	sameGen := t.generation == gen
	t.stateMu.RUnlock()
	if !running || closing || !sameGen || stdin == nil {
		return
	}
	body, err := json.Marshal(jsonRPCNotification{
		JSONRPC: "2.0",
		Method:  mcpCancelledMethod,
		Params:  mcpCancelParams(requestID, reason),
	})
	if err != nil {
		return
	}
	body = append(body, '\n')
	ctx, cancel := context.WithTimeout(context.Background(), DefaultStdioWriteTimeout)
	defer cancel()
	_ = t.writeLine(ctx, gen, stdin, body)
}

// Notify sends one JSON-RPC notification (no id, no response expected).
func (t *StdioTransport) Notify(ctx context.Context, note Notification) error {
	if ctx == nil {
		ctx = context.Background()
	}
	method := strings.TrimSpace(note.Method)
	if method == "" {
		return errors.New("stdio MCP notification method is required")
	}
	t.stateMu.RLock()
	running := t.running
	stdin := t.stdin
	gen := t.generation
	t.stateMu.RUnlock()
	if !running || stdin == nil {
		return errors.New("stdio MCP transport is not running")
	}
	body, err := json.Marshal(jsonRPCNotification{JSONRPC: "2.0", Method: method, Params: note.Params})
	if err != nil {
		return fmt.Errorf("stdio MCP encode notification: %w", err)
	}
	body = append(body, '\n')
	if err := t.writeLine(ctx, gen, stdin, body); err != nil {
		return fmt.Errorf("stdio MCP write %s: %w", method, err)
	}
	return nil
}

// writeLine serializes one JSON-RPC line onto stdin and bounds the write by
// the request context and DefaultStdioWriteTimeout. If the write blocks
// because the server stopped draining stdin, the watcher interrupts it by
// closing our stdin write end (pipe write deadlines do not reliably wake a
// blocked Windows WriteFile). That poisons the stream, so the generation is
// aborted: running is cleared, pending requests fail and the process tree is
// terminated.
func (t *StdioTransport) writeLine(ctx context.Context, gen uint64, stdin io.WriteCloser, data []byte) error {
	t.writeMu.Lock()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			t.writeMu.Unlock()
			return err
		}
	}
	deadline := time.Now().Add(DefaultStdioWriteTimeout)
	if ctx != nil {
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
	}
	deadliner, hasDeadline := stdin.(interface{ SetWriteDeadline(time.Time) error })
	if hasDeadline {
		if err := deadliner.SetWriteDeadline(deadline); err != nil {
			hasDeadline = false
		}
	}
	type writeWatchState struct {
		mu          sync.Mutex
		finished    bool
		interrupted bool
	}
	state := &writeWatchState{}
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		var ctxDone <-chan struct{}
		if ctx != nil {
			ctxDone = ctx.Done()
		}
		select {
		case <-ctxDone:
		case <-timer.C:
		case <-stopWatch:
			return
		}
		state.mu.Lock()
		if state.finished {
			state.mu.Unlock()
			return
		}
		state.interrupted = true
		state.mu.Unlock()
		if hasDeadline {
			_ = deadliner.SetWriteDeadline(time.Now())
		}
		// Closing the write end wakes a blocked pipe Write on Windows too.
		_ = stdin.Close()
	}()
	n, err := stdin.Write(data)
	state.mu.Lock()
	state.finished = true
	interrupted := state.interrupted
	state.mu.Unlock()
	close(stopWatch)
	<-watchDone
	if hasDeadline {
		_ = deadliner.SetWriteDeadline(time.Time{})
	}
	t.writeMu.Unlock()

	if err == nil && n < len(data) {
		err = io.ErrShortWrite
	}
	if interrupted {
		if err == nil {
			err = os.ErrDeadlineExceeded
		}
		t.abortStdioGeneration(gen, err)
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
		}
		return fmt.Errorf("stdio write timed out waiting for the server to read stdin: %w", os.ErrDeadlineExceeded)
	}
	if err == nil {
		return nil
	}
	var ctxErr error
	if ctx != nil {
		ctxErr = ctx.Err()
	}
	if n > 0 {
		// A partial line poisoned the pipe framing even without a timeout
		// (for example the child died mid-write).
		t.abortStdioGeneration(gen, err)
	}
	if ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("stdio write timed out waiting for the server to read stdin: %w", err)
	}
	return err
}

// abortStdioGeneration marks a generation unresponsive after a failed stdin
// write poisoned its framing, terminates its process tree and fails pending
// requests. Stale generations and a Close already draining the process are
// left alone.
func (t *StdioTransport) abortStdioGeneration(gen uint64, cause error) {
	t.stateMu.Lock()
	if t.generation != gen || t.closing {
		t.stateMu.Unlock()
		return
	}
	t.running = false
	cmd := t.cmd
	tree := t.tree
	pending := t.takeStdioPendingLocked()
	t.stateMu.Unlock()
	if cmd != nil {
		terminateStdioTree(cmd, tree)
	}
	if len(pending) > 0 {
		failStdioPending(pending, fmt.Errorf("stdio MCP stdin write failed: %w", cause))
	}
}

// Close stops the child process: it fails pending requests, closes stdin and
// waits GracePeriod for the server to exit on EOF; a process still alive after
// that window is terminated together with its descendants and reaped. Close is
// idempotent and serialized with Start.
func (t *StdioTransport) Close() error {
	t.lifecycleMu.Lock()
	defer t.lifecycleMu.Unlock()

	t.stateMu.Lock()
	if t.cmd == nil {
		t.running = false
		t.stateMu.Unlock()
		return nil
	}
	cmd := t.cmd
	stdin := t.stdin
	done := t.exitDone
	gen := t.generation
	tree := t.tree
	t.closing = true
	t.running = false
	pending := t.takeStdioPendingLocked()
	t.stateMu.Unlock()

	failStdioPending(pending, errors.New("stdio MCP transport closed"))
	if stdin != nil {
		_ = stdin.Close()
	}

	exited := false
	if done == nil {
		terminateStdioTree(cmd, tree)
		exited = true
	} else {
		grace := t.cfg.GracePeriod
		if grace <= 0 {
			grace = DefaultStdioGracePeriod
		}
		timer := time.NewTimer(grace)
		select {
		case <-done:
			timer.Stop()
			exited = true
		case <-timer.C:
			terminateStdioTree(cmd, tree)
			killTimer := time.NewTimer(DefaultStdioTreeKillWait)
			select {
			case <-done:
				killTimer.Stop()
				exited = true
			case <-killTimer.C:
				killTimer.Stop()
			}
		}
	}

	t.stateMu.Lock()
	if t.generation == gen && exited {
		t.running = false
		t.processExited = true
		t.cmd = nil
		t.stdin = nil
		t.exitDone = nil
		t.closing = false
		if t.tree == tree {
			t.tree = nil
		}
	}
	t.stateMu.Unlock()
	if exited {
		tree.close()
		return nil
	}
	return fmt.Errorf("stdio MCP %q: process did not exit after tree kill", stdioLabel(t.cfg))
}

func (t *StdioTransport) takeStdioPendingLocked() map[int64]*stdioPendingRequest {
	t.pendingMu.Lock()
	pending := t.pending
	t.pending = make(map[int64]*stdioPendingRequest)
	t.pendingMu.Unlock()
	return pending
}

func failStdioPending(pending map[int64]*stdioPendingRequest, err error) {
	if err == nil {
		err = errors.New("stdio MCP transport stopped")
	}
	for _, entry := range pending {
		if entry == nil || entry.ch == nil {
			continue
		}
		select {
		case entry.ch <- stdioPendingResponse{err: err}:
		default:
		}
	}
}

// Running reports whether the transport currently owns a live process.
func (t *StdioTransport) Running() bool {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	return t.running
}

// Generation returns the current process generation (incremented on each
// successful Start).
func (t *StdioTransport) Generation() uint64 {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	return t.generation
}

// Pid returns the child process id while it is running, or 0 otherwise.
func (t *StdioTransport) Pid() int {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	if !t.running || t.processExited || t.cmd == nil || t.cmd.Process == nil {
		return 0
	}
	return t.cmd.Process.Pid
}

// WorkingDir returns the resolved working directory of the current or last
// started process (explicit WorkingDir or the dedicated default directory).
func (t *StdioTransport) WorkingDir() string {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	return t.workDir
}

// ExitError returns the error from the last process wait, if any.
func (t *StdioTransport) ExitError() error {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	return t.exitErr
}

// StderrTail returns the retained tail of the child's stderr output.
func (t *StdioTransport) StderrTail() string {
	ring := t.stderrRing()
	if ring == nil {
		return ""
	}
	return ring.String()
}

// StderrBytes returns a copy of the retained stderr bytes.
func (t *StdioTransport) StderrBytes() []byte {
	ring := t.stderrRing()
	if ring == nil {
		return nil
	}
	return ring.Bytes()
}

// StderrLen returns the number of retained stderr bytes.
func (t *StdioTransport) StderrLen() int {
	ring := t.stderrRing()
	if ring == nil {
		return 0
	}
	return ring.Len()
}

// StderrDropped returns how many older stderr bytes were evicted by the ring.
func (t *StdioTransport) StderrDropped() int64 {
	ring := t.stderrRing()
	if ring == nil {
		return 0
	}
	return ring.Dropped()
}

func (t *StdioTransport) stderrRing() *stderrRing {
	t.stateMu.RLock()
	defer t.stateMu.RUnlock()
	return t.stderr
}

func terminateStdioTree(cmd *exec.Cmd, tree *stdioProcessTree) {
	if tree != nil {
		tree.terminate()
	}
	coretool.TerminateCommandTree(cmd)
}

func stdioLabel(cfg StdioConfig) string {
	if name := strings.TrimSpace(cfg.Name); name != "" {
		return name
	}
	if cmd := strings.TrimSpace(cfg.Command); cmd != "" {
		return filepath.Base(cmd)
	}
	return "stdio"
}

// resolveStdioWorkingDir returns the configured working directory or, when
// empty, a dedicated deterministic directory under the MaClaw data directory.
func resolveStdioWorkingDir(cfg StdioConfig) (string, error) {
	explicit, err := ValidateWorkingDir(cfg.WorkingDir)
	if err != nil {
		return "", err
	}
	dir := explicit
	if dir == "" {
		dir = defaultStdioWorkingDir(cfg)
	}
	if !filepath.IsAbs(dir) {
		if abs, absErr := filepath.Abs(dir); absErr == nil {
			dir = abs
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("working dir %q: %w", dir, err)
	}
	return dir, nil
}

func defaultStdioWorkingDir(cfg StdioConfig) string {
	label := strings.TrimSpace(cfg.Name)
	if label == "" {
		base := filepath.Base(strings.TrimSpace(cfg.Command))
		base = strings.TrimSuffix(base, filepath.Ext(base))
		label = base
	}
	if label == "" || label == "." || label == string(filepath.Separator) {
		label = "server"
	}
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(label))
	key := fmt.Sprintf("%s-%08x", sanitizeStdioWorkDirName(label), sum.Sum32())
	return filepath.Join(corelib.MaclawDataDir(), "mcp-work", key)
}

func sanitizeStdioWorkDirName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._ ")
	if out == "" {
		out = "server"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// resolveStdioCommand resolves a relative path command against the child
// working directory so the policy check and the spawned binary agree. Bare
// names stay bare for logon-Path / PATH resolution.
func resolveStdioCommand(command, workingDir string) string {
	command = strings.TrimSpace(command)
	if command == "" || filepath.IsAbs(command) || !strings.ContainsAny(command, `/\`) {
		return command
	}
	if workingDir == "" {
		return command
	}
	return filepath.Join(workingDir, command)
}

func effectiveStdioResponseLineLimit(limit int) int {
	if limit <= 0 {
		return DefaultStdioResponseBytes
	}
	return limit
}

func effectiveStdioStderrLimit(limit int) int {
	if limit == 0 {
		return DefaultStdioStderrBytes
	}
	if limit < 0 {
		return 0
	}
	return limit
}

// stderrRing is a fixed-capacity ring buffer keeping the newest stderr bytes.
type stderrRing struct {
	mu    sync.Mutex
	limit int
	buf   []byte
	start int
	size  int
	total int64
}

func newStderrRing(limit int) *stderrRing {
	if limit < 0 {
		limit = 0
	}
	return &stderrRing{limit: limit}
}

func (r *stderrRing) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.start = 0
	r.size = 0
	r.total = 0
	r.mu.Unlock()
}

func (r *stderrRing) Write(p []byte) (int, error) {
	if r == nil {
		return len(p), nil
	}
	n := len(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total += int64(n)
	if r.limit <= 0 || n == 0 {
		return n, nil
	}
	if len(r.buf) != r.limit {
		r.buf = make([]byte, r.limit)
		r.start = 0
		r.size = 0
	}
	if n >= r.limit {
		copy(r.buf, p[n-r.limit:])
		r.start = 0
		r.size = r.limit
		return n, nil
	}
	for _, b := range p {
		if r.size == r.limit {
			r.buf[r.start] = b
			r.start = (r.start + 1) % r.limit
			continue
		}
		r.buf[r.start+r.size] = b
		r.size++
	}
	return n, nil
}

func (r *stderrRing) bytesLocked() []byte {
	if r.size == 0 {
		return nil
	}
	out := make([]byte, r.size)
	if r.start+r.size <= r.limit {
		copy(out, r.buf[r.start:r.start+r.size])
		return out
	}
	first := copy(out, r.buf[r.start:r.limit])
	copy(out[first:], r.buf[:r.size-first])
	return out
}

// String returns the retained bytes oldest-to-newest.
func (r *stderrRing) String() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.bytesLocked())
}

// Bytes returns a copy of the retained bytes oldest-to-newest.
func (r *stderrRing) Bytes() []byte {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bytesLocked()
}

func (r *stderrRing) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.size
}

func (r *stderrRing) Dropped() int64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dropped := r.total - int64(r.size)
	if dropped < 0 {
		return 0
	}
	return dropped
}
