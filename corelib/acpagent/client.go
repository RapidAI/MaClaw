package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrUnsupportedProtocolVersion is returned when the agent answers initialize
// with a protocol major version this client cannot speak.
var ErrUnsupportedProtocolVersion = errors.New("acpagent: unsupported protocol version")

// Client is a transport-agnostic Agent Client Protocol client.
//
// It speaks ACP over any NDJSON byte stream: the stdio of a spawned external
// agent, a TCP connection to a MaClaw Mode B host, or a tunnel. All transports
// share the same JSON-RPC bookkeeping (pending calls, session/update fan-out,
// agent→client reverse requests), so there is exactly one client
// implementation instead of one per transport.
//
// The client is safe for concurrent use.
type Client struct {
	r      io.Reader
	w      io.Writer
	rw     *bufio.Reader
	closer io.Closer

	writeMu sync.Mutex
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan json.RawMessage

	onUpdate  func(SessionUpdateParams)
	onReverse ReverseRequestHandler

	closed atomic.Bool
	done   chan struct{}
}

// NewClient wraps an NDJSON byte stream as an ACP client.
//
// The caller keeps ownership of the stream: use SetCloser to let Close also
// tear down the underlying connection or process pipes.
func NewClient(r io.Reader, w io.Writer) *Client {
	c := &Client{
		r:       r,
		w:       w,
		rw:      bufio.NewReaderSize(r, 1024*1024),
		pending: map[string]chan json.RawMessage{},
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// SetCloser registers a resource torn down by Close (TCP conn, process pipes).
func (c *Client) SetCloser(closer io.Closer) {
	c.closer = closer
}

// SetUpdateHandler installs the sink for agent→client session/update
// notifications (assistant text, tool calls, plans, mode changes).
func (c *Client) SetUpdateHandler(fn func(SessionUpdateParams)) {
	c.onUpdate = fn
}

// SetReverseHandler installs the sink for agent→client requests that need a
// client answer (session/request_permission, fs/*, terminal/*).
func (c *Client) SetReverseHandler(fn ReverseRequestHandler) {
	c.onReverse = fn
}

// Done closes when the peer stream ends (agent exited, connection lost).
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Close releases the client. Pending calls fail with "connection closed".
func (c *Client) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	c.failPending("connection closed")
	if c.closer != nil {
		return c.closer.Close()
	}
	return nil
}

// Initialize performs the ACP handshake and negotiates the protocol major.
func (c *Client) Initialize(ctx context.Context, params InitializeParams) (*InitializeResult, error) {
	if params.ProtocolVersion == 0 {
		params.ProtocolVersion = ProtocolVersion
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return nil, err
	}
	var res InitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("acpagent: decode initialize result: %w", err)
	}
	if res.ProtocolVersion != ProtocolVersion {
		return nil, fmt.Errorf("%w: agent speaks %d, client speaks %d",
			ErrUnsupportedProtocolVersion, res.ProtocolVersion, ProtocolVersion)
	}
	return &res, nil
}

// Authenticate performs the ACP authenticate handshake.
//
// An agent that requires a credential answers session/new with an
// authentication error until the client authenticates with one of the
// methods the agent advertised in its initialize result.
//
// The method id is sent as "methodId". An agent that expects a different
// params shape gets the exact params through RunnerConfig.AuthParams.
func (c *Client) Authenticate(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	method = strings.TrimSpace(method)
	if method == "" {
		return nil, fmt.Errorf("acpagent: authenticate needs a method id")
	}
	// The caller's map is copied: the method id belongs to this call, and
	// a shared map must not carry it into the next one.
	callParams := make(map[string]any, len(params)+1)
	for key, value := range params {
		callParams[key] = value
	}
	if _, ok := callParams["methodId"]; !ok {
		callParams["methodId"] = method
	}
	raw, err := c.call(ctx, "authenticate", callParams)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// SessionNew opens an ACP session rooted at cwd and returns its session id.
func (c *Client) SessionNew(ctx context.Context, cwd string, mcpServers []map[string]any) (string, error) {
	res, err := c.SessionNewWithResult(ctx, cwd, mcpServers)
	if err != nil {
		return "", err
	}
	return res.SessionID, nil
}

// SessionNewWithResult opens an ACP session rooted at cwd and returns the full
// session/new result, including any advertised models or configOptions.
func (c *Client) SessionNewWithResult(ctx context.Context, cwd string, mcpServers []map[string]any) (*SessionNewResult, error) {
	params := map[string]any{}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if len(mcpServers) > 0 {
		params["mcpServers"] = mcpServers
	}
	raw, err := c.call(ctx, "session/new", params)
	if err != nil {
		return nil, err
	}
	var res SessionNewResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	if res.SessionID == "" {
		return nil, fmt.Errorf("acpagent: session/new returned no sessionId")
	}
	return &res, nil
}

// SessionSetModel selects a model for the active ACP session. It tries the
// standard `session/set_model` method first and falls back to
// `session/set_config_option` (configId="model") when the agent reports
// method-not-found (-32601).
func (c *Client) SessionSetModel(ctx context.Context, sessionID, modelID string) error {
	sessionID = strings.TrimSpace(sessionID)
	modelID = strings.TrimSpace(modelID)
	if sessionID == "" || modelID == "" {
		return nil
	}
	_, err := c.call(ctx, "session/set_model", map[string]any{
		"sessionId": sessionID,
		"modelId":   modelID,
	})
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "-32601") || strings.Contains(strings.ToLower(err.Error()), "method not found") {
		_, fallbackErr := c.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID,
			"configId":  "model",
			"value":     modelID,
		})
		return fallbackErr
	}
	return err
}

// SessionPrompt runs one prompt turn and returns the agent's stop reason.
//
// session/update notifications stream out through the update handler while the
// turn is in flight; the returned stop reason is the terminal signal.
func (c *Client) SessionPrompt(ctx context.Context, sessionID string, prompt []ContentBlock) (string, error) {
	raw, err := c.call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    prompt,
	})
	if err != nil {
		return "", err
	}
	var res SessionPromptResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	return res.StopReason, nil
}

// SessionCancel asks the agent to abandon the in-flight prompt turn.
func (c *Client) SessionCancel(sessionID string) error {
	return c.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// SessionSteer injects text into the agent's running loop without cancelling
// the turn. Agents that do not implement it answer with method-not-found.
func (c *Client) SessionSteer(ctx context.Context, sessionID string, text string) (bool, error) {
	raw, err := c.call(ctx, "session/steer", map[string]any{"sessionId": sessionID, "text": text})
	if err != nil {
		return false, err
	}
	var res SessionSteerResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return false, err
	}
	return res.Accepted, nil
}

// Call forwards an arbitrary JSON-RPC method to the agent (maclaw/* helpers,
// agent-specific extensions).
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, method, params)
}

// Notify sends a JSON-RPC notification to the agent.
func (c *Client) Notify(method string, params any) error {
	return c.notify(method, params)
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.closed.Load() {
		return nil, fmt.Errorf("acpagent: connection closed")
	}
	id := c.nextID.Add(1)
	idRaw, _ := json.Marshal(id)
	ch := make(chan json.RawMessage, 1)
	c.pendingMu.Lock()
	c.pending[string(idRaw)] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, string(idRaw))
		c.pendingMu.Unlock()
	}()

	if err := c.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case raw := <-ch:
		if err := unwrapRPCError(raw); err != nil {
			return nil, err
		}
		return raw, nil
	}
}

func (c *Client) notify(method string, params any) error {
	return c.write(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *Client) write(v any) error {
	if c.closed.Load() {
		return fmt.Errorf("acpagent: connection closed")
	}
	line, err := encodeLine(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.w.Write(line)
	return err
}

func (c *Client) writeResponse(id json.RawMessage, result any, rpcErr *RPCError) error {
	resp := Response{JSONRPC: "2.0", ID: id, Result: result, Error: rpcErr}
	if rpcErr != nil {
		resp.Result = nil
	}
	return c.write(resp)
}

func (c *Client) failPending(message string) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for key, ch := range c.pending {
		wrapped, _ := json.Marshal(map[string]json.RawMessage{
			"__rpc_error__": json.RawMessage(fmt.Sprintf(`{"code":-32000,"message":%q}`, message)),
		})
		select {
		case ch <- wrapped:
		default:
		}
		delete(c.pending, key)
	}
}

func (c *Client) readLoop() {
	defer func() {
		c.closed.Store(true)
		close(c.done)
		c.failPending("connection closed")
	}()
	for {
		line, err := c.rw.ReadBytes('\n')
		if err != nil {
			if len(line) == 0 {
				return
			}
			// Handle a trailing frame without newline, then stop.
			c.handleLine(line)
			return
		}
		for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			continue
		}
		c.handleLine(line)
	}
}

func (c *Client) handleLine(line []byte) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(line, &envelope) != nil {
		return
	}
	if methodRaw, ok := envelope["method"]; ok {
		var method string
		_ = json.Unmarshal(methodRaw, &method)
		idRaw, hasID := envelope["id"]
		if method == "session/update" {
			// A notification carries no id; a peer that mis-sends one still fans out.
			if c.onUpdate != nil {
				var params SessionUpdateParams
				if p, ok := envelope["params"]; ok {
					if json.Unmarshal(p, &params) == nil {
						c.onUpdate(params)
					}
				}
			}
			return
		}
		if hasID && hasRequestID(idRaw) && c.onReverse != nil && method != "" {
			req := Request{JSONRPC: "2.0", ID: idRaw, Method: method}
			if p, ok := envelope["params"]; ok {
				req.Params = p
			}
			go func(r Request) {
				result, rpcErr := c.onReverse(r)
				_ = c.writeResponse(r.ID, result, rpcErr)
			}(req)
		}
		return
	}
	idRaw, ok := envelope["id"]
	if !ok {
		return
	}
	key := string(idRaw)
	c.pendingMu.Lock()
	ch := c.pending[key]
	c.pendingMu.Unlock()
	if ch == nil {
		return
	}
	if errRaw, ok := envelope["error"]; ok && len(errRaw) > 0 && string(errRaw) != "null" {
		wrapped, _ := json.Marshal(map[string]json.RawMessage{"__rpc_error__": errRaw})
		select {
		case ch <- wrapped:
		default:
		}
		return
	}
	result := json.RawMessage("{}")
	if r, ok := envelope["result"]; ok {
		result = r
	}
	select {
	case ch <- result:
	default:
	}
}

// unwrapRPCError turns the encoded error envelope produced by readLoop back
// into a readable Go error.
func unwrapRPCError(raw json.RawMessage) error {
	var wrap map[string]json.RawMessage
	if json.Unmarshal(raw, &wrap) != nil {
		return fmt.Errorf("acpagent: rpc error: %s", string(raw))
	}
	errRaw, ok := wrap["__rpc_error__"]
	if !ok {
		return nil
	}
	var re RPCError
	if json.Unmarshal(errRaw, &re) == nil && re.Message != "" {
		// The typed error keeps the JSON-RPC code, so a caller can report
		// it. The message stays the error text.
		return &re
	}
	return fmt.Errorf("acpagent: rpc error: %s", string(errRaw))
}

// ClientCallTimeout bounds a single client→agent call when the caller does
// not supply its own deadline.
const ClientCallTimeout = 30 * time.Minute
