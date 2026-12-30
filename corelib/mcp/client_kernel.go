package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultClientSessionTTL is how long an initialized Client session stays
	// reusable after its last successful call. Every success slides the
	// deadline forward.
	DefaultClientSessionTTL = 2 * time.Minute
	// DefaultClientMaxToolPages caps how many tools/list pages Client.ListTools
	// follows in one call.
	DefaultClientMaxToolPages = 5
	// DefaultToolResultBytes caps ToolResult.Text. Longer output is cut at a
	// UTF-8 boundary and marked with an explicit truncation line.
	DefaultToolResultBytes = 256 << 10
)

// ReplayPolicy decides whether a tools/call may be sent a second time after
// the server reported the cached session gone (HTTP 404).
type ReplayPolicy int

const (
	// ReplayNever runs a tool at most once. It is the zero value so a write or
	// unknown tool is never replayed by default.
	ReplayNever ReplayPolicy = iota
	// ReplayReadOnly allows one replay after a 404 session refresh. Use it only
	// for tools the caller knows are read-only.
	ReplayReadOnly
)

// CallOptions controls one Client.CallTool call.
type CallOptions struct {
	Replay ReplayPolicy
	// OnProgress, when non-nil, advertises a fresh token in
	// params._meta.progressToken and forwards matching notifications/progress
	// for this call to the callback. Callbacks run on the transport's read path
	// and must return promptly without calling back into the Client.
	OnProgress func(ProgressNotification)
	// Timeout, when positive, bounds this tools/call end to end (including a
	// streamed SSE response) and overrides the transport's default wait. Zero
	// keeps the transport default.
	Timeout time.Duration
}

// ClientOptions tunes a Client kernel. Zero values select the defaults.
type ClientOptions struct {
	// SessionTTL bounds reuse of an initialized session after its last
	// successful call (sliding TTL). Zero uses DefaultClientSessionTTL.
	SessionTTL time.Duration
	// MaxToolPages bounds tools/list pagination. Zero uses
	// DefaultClientMaxToolPages.
	MaxToolPages int
	// MaxResultBytes bounds ToolResult.Text. Zero uses DefaultToolResultBytes;
	// a negative value disables the cap. StructuredContent larger than the cap
	// is dropped and Truncated is set.
	MaxResultBytes int
}

// ServerConfig describes one MCP server for Dial. Command selects the stdio
// transport and EndpointURL selects Streamable HTTP; Transport may name the
// choice explicitly ("stdio", "streamable-http" or "sse").
type ServerConfig struct {
	ID                string
	Transport         string
	EndpointURL       string
	Headers           map[string]string
	APIKey            string
	PublicNetworkOnly *bool
	SessionScope      string
	Command           string
	Args              []string
	Env               map[string]string
	WorkingDir        string
	BaseEnv           []string
	CallTimeout       time.Duration
	GracePeriod       time.Duration
	StderrLimit       int
	ResponseLineLimit int
	SessionTTL        time.Duration
	MaxToolPages      int
	MaxResultBytes    int
}

// Tool is one entry returned by Client.ListTools.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	// ReadOnly is set only when the server published annotations.readOnlyHint.
	// Nil means the server did not say.
	ReadOnly *bool
}

// ToolResult is the normalized result of Client.CallTool.
type ToolResult struct {
	// Text is the model-facing body: text and resource parts in order, binary
	// parts as short summaries, and structuredContent when no text part exists.
	// Output over the result cap is cut at a UTF-8 boundary with an explicit
	// truncation marker.
	Text string
	// StructuredContent carries the server's structuredContent JSON when it fit
	// the result cap; it is nil otherwise.
	StructuredContent json.RawMessage
	// IsError is true when the server marked result.isError. CallTool also
	// returns a *ToolCallError in that case.
	IsError bool
	// Truncated is true when Text or StructuredContent was cut by the cap.
	Truncated bool
}

type clientSession struct {
	id           string
	protocol     string
	capabilities ServerCapabilities
	gen          uint64
	expires      time.Time
}

type clientSessionFlight struct {
	done chan struct{}
	sess clientSession
	err  error
}

// Client is the session kernel over a Transport: it owns initialize
// singleflight, the sliding session TTL, 404-only refresh, read-only replay
// and result normalization. Hosts migrate to it in WP1.4-1.6; the package
// level helpers stay as legacy adapters until then.
type Client struct {
	id             string
	transport      Transport
	ttl            time.Duration
	maxPages       int
	maxResultBytes int
	now            func() time.Time

	mu        sync.Mutex
	session   *clientSession
	flight    *clientSessionFlight
	nextGen   uint64
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

// NewClient builds a Client over transport without touching the network or
// starting a process. The first ListTools/CallTool initializes the session.
func NewClient(transport Transport, opts ClientOptions) *Client {
	ttl := opts.SessionTTL
	if ttl <= 0 {
		ttl = DefaultClientSessionTTL
	}
	pages := opts.MaxToolPages
	if pages <= 0 {
		pages = DefaultClientMaxToolPages
	}
	limit := opts.MaxResultBytes
	if limit == 0 {
		limit = DefaultToolResultBytes
	}
	return &Client{
		id:             "mcp",
		transport:      transport,
		ttl:            ttl,
		maxPages:       pages,
		maxResultBytes: limit,
		now:            time.Now,
	}
}

// Dial builds the transport selected by cfg, starts the stdio process when
// needed and completes the initialize handshake. On failure any started
// process is closed.
func Dial(ctx context.Context, cfg ServerConfig) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	transport, id, err := dialTransport(ctx, cfg)
	if err != nil {
		return nil, err
	}
	client := NewClient(transport, ClientOptions{
		SessionTTL:     cfg.SessionTTL,
		MaxToolPages:   cfg.MaxToolPages,
		MaxResultBytes: cfg.MaxResultBytes,
	})
	client.id = id
	if _, _, err := client.ensureSession(ctx); err != nil {
		_ = transport.Close()
		return nil, err
	}
	return client, nil
}

func dialTransport(ctx context.Context, cfg ServerConfig) (Transport, string, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.Transport))
	command := strings.TrimSpace(cfg.Command)
	endpoint := strings.TrimSpace(cfg.EndpointURL)
	switch kind {
	case "stdio":
	case "streamable-http", "sse", "http":
	case "":
		switch {
		case command != "" && endpoint != "":
			return nil, "", errors.New("MCP server config has both command and endpoint_url; set Transport")
		case command != "":
			kind = "stdio"
		case endpoint != "":
			kind = "streamable-http"
		default:
			return nil, "", errors.New("MCP server config requires command or endpoint_url")
		}
	default:
		return nil, "", fmt.Errorf("unsupported MCP transport: %q", cfg.Transport)
	}
	if kind == "stdio" {
		tr := NewStdioTransport(StdioConfig{
			Name:              cfg.ID,
			Command:           cfg.Command,
			Args:              cfg.Args,
			Env:               cfg.Env,
			WorkingDir:        cfg.WorkingDir,
			BaseEnv:           cfg.BaseEnv,
			CallTimeout:       cfg.CallTimeout,
			GracePeriod:       cfg.GracePeriod,
			StderrLimit:       cfg.StderrLimit,
			ResponseLineLimit: cfg.ResponseLineLimit,
		})
		if err := tr.Start(ctx); err != nil {
			return nil, "", err
		}
		id := strings.TrimSpace(cfg.ID)
		if id == "" {
			id = stdioLabel(tr.cfg)
		}
		return tr, id, nil
	}
	if endpoint == "" {
		return nil, "", errors.New("MCP HTTP server config requires endpoint_url")
	}
	if kind == "http" {
		kind = "streamable-http"
	}
	tr := NewHTTPTransport(MCPServerConfig{
		EndpointURL:       endpoint,
		Transport:         kind,
		Headers:           cfg.Headers,
		APIKey:            cfg.APIKey,
		PublicNetworkOnly: cfg.PublicNetworkOnly,
		SessionScope:      cfg.SessionScope,
	})
	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		id = endpoint
	}
	return tr, id, nil
}

// ID returns the client's server identifier (config ID or derived label).
func (c *Client) ID() string {
	if c == nil {
		return ""
	}
	return c.id
}

// SessionInfo returns the current session id (empty for stateless servers)
// and the negotiated protocol version. Both are empty before initialize.
func (c *Client) SessionInfo() (sessionID, protocol string) {
	if c == nil {
		return "", ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil {
		return "", ""
	}
	return c.session.id, c.session.protocol
}

// Close closes the underlying transport. It is idempotent; calls after Close
// fail with a closed-client error.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.session = nil
		tr := c.transport
		c.mu.Unlock()
		if tr != nil {
			c.closeErr = tr.Close()
		}
	})
	return c.closeErr
}

// TerminateSession ends the server-side session when the transport supports
// it (Streamable HTTP DELETE) and forgets the local session so the next call
// initializes again. A client that never initialized is a no-op once the
// transport supports termination; a transport without session termination
// reports ErrNotImplemented. The local session is cleared only after the
// transport accepted the termination.
func (c *Client) TerminateSession(ctx context.Context) error {
	if c == nil {
		return errors.New("mcp client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("mcp client is closed")
	}
	tr := c.transport
	var sess clientSession
	haveSession := c.session != nil
	if haveSession {
		sess = *c.session
	}
	c.mu.Unlock()
	if tr == nil {
		return errors.New("mcp client has no transport")
	}
	terminator, ok := tr.(SessionTerminator)
	if !ok {
		return fmt.Errorf("MCP transport does not support session termination: %w", ErrNotImplemented)
	}
	if !haveSession {
		return nil
	}
	if err := terminator.TerminateSession(ctx, sess.id, sess.protocol); err != nil {
		return err
	}
	c.mu.Lock()
	if c.session != nil && c.session.gen == sess.gen {
		c.session = nil
	}
	c.mu.Unlock()
	return nil
}

// OpenNotificationStream opens the server's GET SSE notification stream on
// the current session and forwards each JSON-RPC notification to
// onNotification. It initializes the session when needed and blocks until ctx
// is done, onNotification returns an error, or the stream ends permanently
// (for example HTTP 405 or a rejected session). A rejected cached session
// (HTTP 404) is invalidated so the next call initializes a new one.
// Transports without a notification stream report ErrNotImplemented.
func (c *Client) OpenNotificationStream(ctx context.Context, onNotification func(ServerNotification) error) error {
	if c == nil {
		return errors.New("mcp client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if onNotification == nil {
		return errors.New("MCP notification handler is nil")
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("mcp client is closed")
	}
	tr := c.transport
	c.mu.Unlock()
	if tr == nil {
		return errors.New("mcp client has no transport")
	}
	streamer, ok := tr.(NotificationStreamer)
	if !ok {
		return fmt.Errorf("MCP transport does not support a notification stream: %w", ErrNotImplemented)
	}
	sess, _, err := c.ensureSession(ctx)
	if err != nil {
		return err
	}
	var handlerErr error
	forward := func(note ServerNotification) error {
		if err := onNotification(note); err != nil {
			handlerErr = err
			return err
		}
		return nil
	}
	err = streamer.OpenNotificationStream(ctx, sess.id, sess.protocol, forward)
	// A handler failure stops the stream without touching the session, even
	// when the handler's message happens to mention HTTP 404.
	if err != nil && ctx.Err() == nil && handlerErr == nil && mcpClientStaleSession(err) {
		c.invalidateSession(sess.gen)
	}
	return err
}

// ensureSession returns the cached session or initializes one through a
// per-client singleflight. cached is true only when an existing session was
// reused, which is what permits a 404 to be retried safely under ReplayReadOnly.
// A 404 on a freshly initialized session still forgets that session so the next
// call initializes again instead of reusing a rejected one.
func (c *Client) ensureSession(ctx context.Context) (clientSession, bool, error) {
	if c == nil {
		return clientSession{}, false, errors.New("mcp client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return clientSession{}, false, errors.New("mcp client is closed")
	}
	if c.transport == nil {
		c.mu.Unlock()
		return clientSession{}, false, errors.New("mcp client has no transport")
	}
	if c.session != nil && c.now().Before(c.session.expires) {
		sess := *c.session
		c.mu.Unlock()
		return sess, true, nil
	}
	if flight := c.flight; flight != nil {
		c.mu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return clientSession{}, false, flight.err
			}
			return flight.sess, false, nil
		case <-ctx.Done():
			return clientSession{}, false, ctx.Err()
		}
	}
	flight := &clientSessionFlight{done: make(chan struct{})}
	c.flight = flight
	c.mu.Unlock()

	sess, err := c.handshake(ctx)

	c.mu.Lock()
	if err == nil && c.closed {
		err = errors.New("mcp client is closed")
	}
	if err == nil {
		c.nextGen++
		sess.gen = c.nextGen
		sess.expires = c.now().Add(c.ttl)
		stored := sess
		c.session = &stored
	}
	flight.sess = sess
	flight.err = err
	if c.flight == flight {
		c.flight = nil
	}
	close(flight.done)
	c.mu.Unlock()
	if err != nil {
		return clientSession{}, false, err
	}
	return sess, false, nil
}

// handshake negotiates the newest protocol version the server accepts, sends
// notifications/initialized and returns the resulting session. A server that
// returns no Mcp-Session-Id is still initialized and cached; it just has an
// empty session id.
func (c *Client) handshake(ctx context.Context) (clientSession, error) {
	var lastErr error
	for _, version := range mcpSupportedProtocolVersions {
		resp, err := c.transport.RoundTrip(ctx, Request{
			Method: "initialize",
			Params: map[string]any{
				"protocolVersion": version,
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "maclaw", "version": "1.0.0"},
			},
		})
		if err != nil {
			lastErr = err
			if ctx.Err() != nil || mcpAuthError(err) {
				return clientSession{}, err
			}
			if !mcpProtocolRejected(err) {
				return clientSession{}, fmt.Errorf("MCP initialize failed: %w", err)
			}
			continue
		}
		negotiated, verr := mcpNegotiatedVersion(resp.Result, version)
		if verr != nil {
			return clientSession{}, verr
		}
		if err := c.transport.Notify(ctx, Notification{
			Method:          "notifications/initialized",
			Params:          map[string]any{},
			SessionID:       resp.SessionID,
			ProtocolVersion: negotiated,
		}); err != nil {
			return clientSession{}, fmt.Errorf("MCP notifications/initialized failed: %w", err)
		}
		caps := ParseServerCapabilities(resp.Result)
		return clientSession{id: resp.SessionID, protocol: negotiated, capabilities: caps}, nil
	}
	if lastErr != nil {
		return clientSession{}, fmt.Errorf("MCP initialize failed for all supported protocol versions: %w", lastErr)
	}
	return clientSession{}, errors.New("MCP initialize failed for all supported protocol versions")
}

// mcpClientStaleSession reports whether err is an HTTP 404 transport failure.
// A JSON-RPC protocol error is a completed server rejection even if its
// message mentions HTTP 404, so it must never trigger a session refresh or a
// replay.
func mcpClientStaleSession(err error) bool {
	if err == nil {
		return false
	}
	var protocol *JSONRPCProtocolError
	if errors.As(err, &protocol) {
		return false
	}
	var handlerErr *mcpNotificationHandlerError
	if errors.As(err, &handlerErr) {
		return false
	}
	return mcpStaleSession(err)
}

func (c *Client) noteSessionSuccess(gen uint64, responseSessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.session == nil || c.session.gen != gen {
		return
	}
	if strings.TrimSpace(responseSessionID) != "" {
		c.session.id = responseSessionID
	}
	c.session.expires = c.now().Add(c.ttl)
}

func (c *Client) invalidateSession(gen uint64) {
	c.mu.Lock()
	if c.session != nil && c.session.gen == gen {
		c.session = nil
	}
	c.mu.Unlock()
}

// roundTrip sends one request on the current session. An HTTP 404 always
// forgets the session; replayStale decides whether a request on a reused
// session is sent a second time after a fresh initialize.
func (c *Client) roundTrip(ctx context.Context, method string, params any, replayStale bool) (Response, error) {
	return c.roundTripWithProgress(ctx, method, params, replayStale, nil, nil, 0)
}

// roundTripWithProgress is roundTrip plus optional progress routing and a
// per-request timeout. A 404 refresh and replay reuse the same token, callback
// and timeout.
func (c *Client) roundTripWithProgress(ctx context.Context, method string, params any, replayStale bool, progressToken json.RawMessage, onProgress func(ProgressNotification), timeout time.Duration) (Response, error) {
	method = strings.TrimSpace(method)
	if method == "" {
		return Response{}, errors.New("mcp request method is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	sess, cached, err := c.ensureSession(ctx)
	if err != nil {
		return Response{}, err
	}
	resp, err := c.transport.RoundTrip(ctx, Request{
		Method:          method,
		Params:          params,
		SessionID:       sess.id,
		ProtocolVersion: sess.protocol,
		ProgressToken:   progressToken,
		OnProgress:      onProgress,
		Timeout:         timeout,
	})
	if err == nil {
		c.noteSessionSuccess(sess.gen, resp.SessionID)
		return resp, nil
	}
	if ctx.Err() != nil {
		return Response{}, err
	}
	if !mcpClientStaleSession(err) {
		return Response{}, err
	}
	// Forget the rejected session in both cases: a fresh session the server
	// already rejects must not stay cached until its TTL expires.
	c.invalidateSession(sess.gen)
	if !cached {
		// Only a reused session proves the request reached a session the
		// server once accepted, so a fresh session's 404 is never replayed.
		return Response{}, err
	}
	if !replayStale {
		return Response{}, fmt.Errorf("%w: outcome unknown; not retried", err)
	}
	fresh, _, ferr := c.ensureSession(ctx)
	if ferr != nil {
		return Response{}, ferr
	}
	resp, err = c.transport.RoundTrip(ctx, Request{
		Method:          method,
		Params:          params,
		SessionID:       fresh.id,
		ProtocolVersion: fresh.protocol,
		ProgressToken:   progressToken,
		OnProgress:      onProgress,
		Timeout:         timeout,
	})
	if err != nil {
		if mcpClientStaleSession(err) {
			c.invalidateSession(fresh.gen)
		}
		return Response{}, err
	}
	c.noteSessionSuccess(fresh.gen, resp.SessionID)
	return resp, nil
}

// Capabilities returns the server capabilities negotiated during initialize,
// initializing a session first if needed.
func (c *Client) Capabilities(ctx context.Context) (ServerCapabilities, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, _, err := c.ensureSession(ctx)
	if err != nil {
		return ServerCapabilities{}, err
	}
	return sess.capabilities, nil
}

// ListTools returns the server's tools, following nextCursor until the list
// ends. Duplicate names are dropped (first wins). A repeated cursor or
// exceeding MaxToolPages is an explicit error rather than a silent partial
// list, and a stale session is refreshed and the read replayed once.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var tools []Tool
	seenNames := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.roundTrip(ctx, "tools/list", params, true)
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(resp.Result)) > 0 {
			var probe struct {
				Tools json.RawMessage `json:"tools"`
			}
			if err := json.Unmarshal(resp.Result, &probe); err != nil {
				return nil, fmt.Errorf("MCP tools/list result: %w", err)
			}
		}
		for _, entry := range parseMCPToolsList(resp.Result) {
			name := strings.TrimSpace(entry.ToolName)
			if name == "" || seenNames[name] {
				continue
			}
			seenNames[name] = true
			tools = append(tools, Tool{
				Name:        name,
				Description: entry.Description,
				InputSchema: entry.InputSchema,
				ReadOnly:    entry.ReadOnly,
			})
		}
		next := mcpToolsCursor(resp.Result)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP tools/list returned repeated cursor %q", next)
		}
		if page+1 >= c.maxPages {
			return nil, fmt.Errorf("MCP tools/list exceeded %d page limit", c.maxPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return tools, nil
}

// CallTool runs tools/call and returns the normalized result. A JSON-RPC
// error or result.isError becomes a *ToolCallError (never a success); a
// 404 session refresh only replays when CallOptions.Replay is ReplayReadOnly.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any, opt CallOptions) (ToolResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ToolResult{}, errors.New("mcp tool name is required")
	}
	if args == nil {
		args = map[string]any{}
	}
	params := map[string]any{
		"name":      name,
		"arguments": args,
	}
	var progressToken json.RawMessage
	onProgress := opt.OnProgress
	if onProgress != nil {
		token := nextMCPProgressToken()
		params["_meta"] = map[string]any{"progressToken": token}
		raw, err := json.Marshal(token)
		if err != nil {
			return ToolResult{}, fmt.Errorf("MCP progress token: %w", err)
		}
		progressToken = raw
		tokenKey, _ := progressTokenKey(raw)
		callback := onProgress
		onProgress = func(note ProgressNotification) {
			key, ok := progressTokenKey(note.ProgressToken)
			if !ok || key != tokenKey {
				return
			}
			callback(note)
		}
	}
	resp, err := c.roundTripWithProgress(ctx, "tools/call", params, opt.Replay == ReplayReadOnly, progressToken, onProgress, opt.Timeout)
	if err != nil {
		if toolErr, ok := JSONRPCToolCallError(err); ok {
			return ToolResult{IsError: true, Text: toolErr.Message}, toolErr
		}
		return ToolResult{}, err
	}
	return c.normalizeToolResult(resp.Result)
}

type mcpContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
	URI      string `json:"uri"`
	Name     string `json:"name"`
	Resource *struct {
		URI      string `json:"uri"`
		Text     string `json:"text"`
		MimeType string `json:"mimeType"`
	} `json:"resource"`
}

func parseMCPContentParts(raw json.RawMessage) ([]string, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		if strings.TrimSpace(text) == "" {
			return nil, true, nil
		}
		return []string{text}, true, nil
	}
	var items []mcpContentItem
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, true, err
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		switch kind {
		case "", "text":
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			}
		case "resource":
			if item.Resource != nil {
				if strings.TrimSpace(item.Resource.Text) != "" {
					parts = append(parts, item.Resource.Text)
				} else if uri := strings.TrimSpace(item.Resource.URI); uri != "" {
					parts = append(parts, uri)
				}
				continue
			}
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			} else if uri := strings.TrimSpace(item.URI); uri != "" {
				parts = append(parts, uri)
			}
		case "resource_link":
			uri := strings.TrimSpace(item.URI)
			if uri == "" {
				uri = strings.TrimSpace(item.Name)
			}
			if uri != "" {
				parts = append(parts, "[resource_link: "+uri+"]")
			}
		case "image", "audio":
			parts = append(parts, summarizeMCPBinary(kind, item.MimeType, item.Data))
		default:
			switch {
			case strings.TrimSpace(item.Text) != "":
				parts = append(parts, item.Text)
			case item.Data != "":
				parts = append(parts, summarizeMCPBinary(kind, item.MimeType, item.Data))
			default:
				parts = append(parts, "["+kind+" content]")
			}
		}
	}
	return parts, true, nil
}

func summarizeMCPBinary(kind, mimeType, data string) string {
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "application/octet-stream"
	}
	if data == "" {
		return "[" + kind + " " + mimeType + "]"
	}
	n := len(data) * 3 / 4
	if strings.HasSuffix(data, "==") {
		n -= 2
	} else if strings.HasSuffix(data, "=") {
		n -= 1
	}
	if n < 0 {
		n = 0
	}
	return fmt.Sprintf("[%s %s, %d bytes]", kind, mimeType, n)
}

func compactMCPJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return append(json.RawMessage(nil), trimmed...)
	}
	return append(json.RawMessage(nil), buf.Bytes()...)
}

func (c *Client) normalizeToolResult(raw json.RawMessage) (ToolResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ToolResult{}, nil
	}
	var direct string
	if err := json.Unmarshal(trimmed, &direct); err == nil {
		return c.finishToolResult(ToolResult{Text: direct}), nil
	}
	var payload struct {
		Content           json.RawMessage `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return c.finishToolResult(ToolResult{Text: string(trimmed)}), nil
	}
	var probe map[string]json.RawMessage
	probeErr := json.Unmarshal(trimmed, &probe)
	_, hasContent := probe["content"]
	_, hasStructured := probe["structuredContent"]
	_, hasIsError := probe["isError"]
	if probeErr != nil {
		return c.finishToolResult(ToolResult{Text: string(trimmed)}), nil
	}
	parts, present, err := parseMCPContentParts(payload.Content)
	if err != nil && present && hasContent {
		return ToolResult{}, fmt.Errorf("invalid tools/call content: %w", err)
	}
	structured := compactMCPJSON(payload.StructuredContent)
	text := strings.Join(parts, "\n")
	if strings.TrimSpace(text) == "" && len(structured) > 0 {
		text = string(structured)
	}
	if strings.TrimSpace(text) == "" && !hasContent && !hasStructured && !hasIsError {
		text = string(trimmed)
	}
	out := c.finishToolResult(ToolResult{
		Text:              text,
		StructuredContent: structured,
		IsError:           payload.IsError,
	})
	if out.IsError {
		message := strings.TrimSpace(out.Text)
		if message == "" {
			message = "unknown tool error"
		}
		out.Text = message
		return out, &ToolCallError{Message: message}
	}
	return out, nil
}

func (c *Client) finishToolResult(in ToolResult) ToolResult {
	limit := c.maxResultBytes
	if limit == 0 {
		limit = DefaultToolResultBytes
	}
	if limit < 0 {
		return in
	}
	if len(in.StructuredContent) > limit {
		in.Truncated = true
		in.StructuredContent = nil
	}
	if len(in.Text) > limit {
		in.Truncated = true
		in.Text = truncateMCPResultText(in.Text, limit)
	}
	return in
}

func truncateMCPResultText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n…[truncated: MCP result exceeded %d bytes]", limit)
}
