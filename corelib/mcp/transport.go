package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrNotImplemented reports that a transport hook is declared for protocol
// completeness but is not wired in this client yet.
var ErrNotImplemented = errors.New("mcp: not implemented")

// ErrNotificationStreamUnsupported reports that the server answered the GET
// notification stream with HTTP 405. Streamable HTTP makes the stream
// optional, so a caller can fall back to polling or simply stop listening.
var ErrNotificationStreamUnsupported = errors.New("mcp: GET notification stream not supported")

// ServerNotification is one JSON-RPC notification received on a server's GET
// SSE notification stream. Server-initiated requests and JSON-RPC responses
// are not delivered here yet.
type ServerNotification struct {
	Method string
	Params json.RawMessage
}

// NotificationStreamer is the optional Transport capability for the GET SSE
// notification stream of Streamable HTTP. OpenNotificationStream blocks until
// ctx is done, onNotification returns an error, or the server refuses the
// stream permanently; transient disconnects are retried transparently with
// Last-Event-ID.
type NotificationStreamer interface {
	OpenNotificationStream(ctx context.Context, sessionID, protocolVersion string, onNotification func(ServerNotification) error) error
}

// SessionTerminator is the optional Transport capability for ending a
// stateful server session (DELETE in Streamable HTTP).
type SessionTerminator interface {
	TerminateSession(ctx context.Context, sessionID, protocolVersion string) error
}

// Request is one JSON-RPC request sent through a Transport.
type Request struct {
	Method string
	Params any
	// SessionID is sent as Mcp-Session-Id when non-empty.
	SessionID string
	// ProtocolVersion is sent as MCP-Protocol-Version when non-empty.
	ProtocolVersion string
	// Timeout, when positive, overrides the transport's default per-request
	// wait (StdioConfig.CallTimeout for stdio, the 30s HTTP client cap for
	// HTTPTransport). A positive HTTP timeout replaces that client cap and
	// its built-in response-header guard for the request, so a streamed SSE
	// response or a synchronous tool that answers only when it finishes can
	// run up to it; the caller's context can still cancel earlier. Zero
	// keeps the transport default.
	Timeout time.Duration
	// ProgressToken is the JSON string or number this request advertised as
	// params._meta.progressToken. Transports route matching
	// notifications/progress payloads to OnProgress.
	ProgressToken json.RawMessage
	// OnProgress, when non-nil, receives notifications/progress whose token
	// matches ProgressToken while this request is in flight. Callbacks run on
	// the transport's read path, must return promptly, and must not call back
	// into the transport or client. Delivery observed before the response
	// completes before RoundTrip returns; a callback already running when the
	// request ends finishes before RoundTrip returns.
	OnProgress func(ProgressNotification)
}

// Response is the result of one JSON-RPC request.
type Response struct {
	Result json.RawMessage
	// SessionID is the response's Mcp-Session-Id when the server set one.
	SessionID string
}

// Notification is one JSON-RPC notification (no id).
type Notification struct {
	Method          string
	Params          any
	SessionID       string
	ProtocolVersion string
}

// Transport is the protocol-level transport contract shared by the HTTP and
// stdio transports. Session lifecycle (initialize, discovery, replay) stays
// in the Client layer.
type Transport interface {
	RoundTrip(ctx context.Context, req Request) (Response, error)
	Notify(ctx context.Context, note Notification) error
	Close() error
}
