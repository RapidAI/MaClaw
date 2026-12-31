package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	mcpssesub "github.com/RapidAI/CodeClaw/corelib/mcp/sse"
	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

var mcpPublicProxy proxyutil.DynamicProxy

// SetPublicProxy configures an explicit GUI proxy for public-network remote MCP
// servers. Ambient HTTP(S)_PROXY environment variables are never used, and
// loopback / private / metadata hosts always bypass the proxy.
func SetPublicProxy(cfg proxyutil.Config) {
	if mcpPublicProxy.Set(cfg) {
		log.Printf("[proxy] mcp.public updated: %s", mcpPublicProxy.Get().Summary())
	}
}

func isLocalOrPrivateMCPHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return true
		}
		if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true // CGNAT 100.64.0.0/10
		}
	}
	return false
}

// mcpSupportedProtocolVersions lists the MCP protocol revisions this client
// can negotiate, newest first. 2025-11-25 is accepted by the GUI inbound
// endpoint; older revisions stay as fallbacks for servers that reject it.
var mcpSupportedProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

func mcpProtocolVersionSupported(version string) bool {
	for _, supported := range mcpSupportedProtocolVersions {
		if supported == version {
			return true
		}
	}
	return false
}

// mcpNegotiatedVersion validates the initialize result. A server may select a
// supported revision other than the requested one (the protocol negotiates),
// but a revision this client does not implement is an error, never a silent
// success. A result that omits protocolVersion keeps the requested version for
// compatibility with legacy servers.
func mcpNegotiatedVersion(raw json.RawMessage, requested string) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return requested, nil
	}
	var body struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", fmt.Errorf("invalid initialize result: %w", err)
	}
	version := strings.TrimSpace(body.ProtocolVersion)
	if version == "" {
		return requested, nil
	}
	if !mcpProtocolVersionSupported(version) {
		return "", fmt.Errorf("MCP server selected unsupported protocol version %q", version)
	}
	return version, nil
}

// HTTPTransport is the Streamable HTTP Transport. It wraps the package's
// guarded request path; the legacy package-level functions remain as
// adapters over the same code.
type HTTPTransport struct {
	Config MCPServerConfig
}

// NewHTTPTransport builds an HTTPTransport for config.
func NewHTTPTransport(config MCPServerConfig) *HTTPTransport {
	return &HTTPTransport{Config: config}
}

// RoundTrip sends one JSON-RPC request and returns its validated result.
// An SSE response is always read incrementally: matching notifications/progress
// reach req.OnProgress (when set) before the call completes, and a server that
// keeps the POST stream open after its reply does not block the call. Caller
// cancellation or a deadline sends a best-effort notifications/cancelled.
func (t *HTTPTransport) RoundTrip(ctx context.Context, req Request) (Response, error) {
	raw, sid, err := postMCPWithOptions(ctx, t.Config, req.Method, req.Params, req.SessionID, req.ProtocolVersion, false, postMCPOptions{
		progressToken: req.ProgressToken,
		onProgress:    req.OnProgress,
		sendCancel:    true,
		timeout:       req.Timeout,
	})
	if err != nil {
		return Response{}, err
	}
	return Response{Result: raw, SessionID: sid}, nil
}

// Notify sends one JSON-RPC notification. HTTP 200/202/204 is success.
func (t *HTTPTransport) Notify(ctx context.Context, note Notification) error {
	_, _, err := postMCP(ctx, t.Config, note.Method, note.Params, note.SessionID, note.ProtocolVersion, true)
	return err
}

// Close implements Transport. Streamable HTTP holds no connection owned by
// this value, so there is nothing to release.
func (t *HTTPTransport) Close() error { return nil }

const (
	mcpNotificationDefaultDelay = 250 * time.Millisecond
	mcpNotificationMaxDelay     = 5 * time.Second
	mcpNotificationMinRetry     = 10 * time.Millisecond
	mcpNotificationMaxRetry     = 30 * time.Second
	// mcpNotificationMaxLineBytes bounds one SSE line and one event payload on
	// the long-lived notification stream, matching the 10 MiB response cap.
	mcpNotificationMaxLineBytes = 10 << 20
	// mcpMaxResponseBytes bounds the total body of one streamed SSE response,
	// matching the buffered postMCP response cap.
	mcpMaxResponseBytes = 10 << 20
)

// validateMCPRemoteConfig applies the checks shared by every outbound MCP
// HTTP call: transport name, endpoint syntax, the optional public-network
// SSRF guard and the unconditional cloud-metadata guard. publicOnly reports
// whether the public-network guarded client must be used.
func validateMCPRemoteConfig(config MCPServerConfig) (publicOnly bool, err error) {
	switch config.Transport {
	case "sse", "streamable-http", "":
	default:
		return false, fmt.Errorf("unsupported MCP transport: %q (only \"sse\" and \"streamable-http\" are supported for server-side validation)", config.Transport)
	}
	publicOnly = config.PublicNetworkOnly != nil && *config.PublicNetworkOnly
	if config.EndpointURL == "" {
		return false, fmt.Errorf("MCP server endpoint URL is empty")
	}
	if _, err := url.ParseRequestURI(config.EndpointURL); err != nil {
		return false, fmt.Errorf("invalid MCP server endpoint URL: %w", err)
	}
	if publicOnly {
		if _, err := websearch.ValidatePublicHTTPURL(config.EndpointURL); err != nil {
			return false, fmt.Errorf("MCP endpoint URL rejected by SSRF guard: %w", err)
		}
	}
	if host, err := mcpEndpointHost(config.EndpointURL); err == nil && isAlwaysBlockedMCPHost(host) {
		return false, fmt.Errorf("MCP endpoint host %q is always blocked (cloud metadata or link-local)", host)
	}
	return publicOnly, nil
}

// OpenNotificationStream opens the GET SSE notification stream of a
// Streamable HTTP server and forwards every JSON-RPC notification to
// onNotification. It blocks until ctx is done, onNotification returns an
// error, or the server refuses the stream permanently.
//
// The request reuses the configuration checks and dial/redirect guards of
// RoundTrip through a client without an overall timeout, so a long-lived
// stream is not cut at 30 seconds. Transient failures (network errors, stream
// EOF, HTTP 408/429/5xx) are retried with exponential backoff or the server's
// retry: hint, carrying the last event id as Last-Event-ID so the server can
// resume. HTTP 405 is reported as ErrNotificationStreamUnsupported; other
// non-retryable statuses and a non-SSE content type are explicit errors.
// JSON-RPC responses, server-initiated requests (method with a non-null id)
// and non-message events are ignored on this stream. A handler error stops
// the stream immediately and is returned wrapped.
func (t *HTTPTransport) OpenNotificationStream(ctx context.Context, sessionID, protocolVersion string, onNotification func(ServerNotification) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if onNotification == nil {
		return fmt.Errorf("MCP notification handler is nil")
	}
	publicOnly, err := validateMCPRemoteConfig(t.Config)
	if err != nil {
		return err
	}
	client := newMCPNotificationClient(publicOnly)
	lastEventID := ""
	var serverRetry time.Duration
	delay := mcpNotificationDefaultDelay

	waitBeforeReconnect := func() error {
		wait := delay
		if serverRetry > 0 {
			wait = serverRetry
		} else {
			if delay < mcpNotificationDefaultDelay {
				delay = mcpNotificationDefaultDelay
			}
			delay *= 2
			if delay > mcpNotificationMaxDelay {
				delay = mcpNotificationMaxDelay
			}
		}
		if wait < mcpNotificationMinRetry {
			wait = mcpNotificationMinRetry
		}
		if wait > mcpNotificationMaxRetry {
			wait = mcpNotificationMaxRetry
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, t.Config.EndpointURL, nil)
		if err != nil {
			return fmt.Errorf("failed to create MCP notification request: %w", err)
		}
		for key, value := range t.Config.Headers {
			httpReq.Header.Set(key, value)
		}
		httpReq.Header.Set("Accept", "text/event-stream")
		httpReq.Header.Set("Cache-Control", "no-cache")
		if sessionID != "" {
			httpReq.Header.Set("Mcp-Session-Id", sessionID)
		}
		if protocolVersion != "" {
			httpReq.Header.Set("MCP-Protocol-Version", protocolVersion)
		}
		if t.Config.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+t.Config.APIKey)
		}
		if lastEventID != "" {
			httpReq.Header.Set("Last-Event-ID", lastEventID)
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if werr := waitBeforeReconnect(); werr != nil {
				return werr
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			status := resp.StatusCode
			switch {
			case status == http.StatusMethodNotAllowed:
				return fmt.Errorf("MCP GET notification stream: %w", ErrNotificationStreamUnsupported)
			case mcpNotificationRetryableStatus(status):
				if werr := waitBeforeReconnect(); werr != nil {
					return werr
				}
				continue
			default:
				return fmt.Errorf("MCP server returned HTTP %d for GET notification stream", status)
			}
		}
		contentType := resp.Header.Get("Content-Type")
		if !strings.Contains(strings.ToLower(contentType), "text/event-stream") {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			return fmt.Errorf("MCP GET notification stream returned unexpected content type %q", contentType)
		}

		received := false
		var handlerErr error
		streamErr := mcpssesub.ParseStream(resp.Body, mcpNotificationMaxLineBytes, func(ev mcpssesub.StreamEvent) error {
			if ev.LastEventID != "" {
				lastEventID = ev.LastEventID
			}
			if ev.RetryMillis > 0 {
				serverRetry = time.Duration(ev.RetryMillis) * time.Millisecond
			}
			if ev.Event != "message" {
				return nil
			}
			note, ok := parseServerNotification(ev.Data)
			if !ok {
				return nil
			}
			if err := onNotification(note); err != nil {
				handlerErr = err
				return err
			}
			received = true
			return nil
		})
		_ = resp.Body.Close()
		if handlerErr != nil {
			return &mcpNotificationHandlerError{err: handlerErr}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A read error or an oversized frame ends this connection; the loop
		// reconnects after backoff (permanent refusals were handled above).
		_ = streamErr
		if received {
			delay = mcpNotificationDefaultDelay
		}
		if werr := waitBeforeReconnect(); werr != nil {
			return werr
		}
	}
}

// mcpNotificationHandlerError wraps a failure returned by the caller's
// onNotification callback. It is not a transport or session error even when
// its message mentions HTTP 404, so session-refresh logic must ignore it.
type mcpNotificationHandlerError struct{ err error }

func (e *mcpNotificationHandlerError) Error() string {
	return "MCP notification handler: " + e.err.Error()
}

func (e *mcpNotificationHandlerError) Unwrap() error { return e.err }

// parseServerNotification extracts one JSON-RPC notification from a GET SSE
// event data payload. Responses and server-initiated requests (a method with
// a non-null id) are not delivered on this stream yet; malformed or unrelated
// payloads are ignored.
func parseServerNotification(data string) (ServerNotification, bool) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return ServerNotification{}, false
	}
	var msg struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(trimmed), &msg); err != nil {
		return ServerNotification{}, false
	}
	method := strings.TrimSpace(msg.Method)
	if method == "" {
		return ServerNotification{}, false
	}
	if id := bytes.TrimSpace(msg.ID); len(id) > 0 && string(id) != "null" {
		return ServerNotification{}, false
	}
	return ServerNotification{Method: method, Params: msg.Params}, true
}

// mcpNotificationRetryableStatus reports HTTP statuses that may succeed on a
// later notification-stream attempt.
func mcpNotificationRetryableStatus(status int) bool {
	if status == http.StatusRequestTimeout || status == http.StatusTooManyRequests {
		return true
	}
	return status >= 500 && status <= 599
}

// newMCPNotificationClient builds the guarded client used for long-lived GET
// SSE streams. Unlike pickMCPClient it has no overall timeout: the request
// context controls the stream lifetime, while dial, TLS and response-header
// timeouts still bound connection setup. Proxy is disabled and every redirect
// is re-validated exactly like the ordinary MCP request client.
func newMCPNotificationClient(publicOnly bool) *http.Client {
	if publicOnly {
		return websearch.NewPublicHTTPClient(0)
	}
	return newMCPPrivateClient(0)
}

// TerminateSession asks a stateful Streamable HTTP server to end the session
// with DELETE. HTTP 200, 202 and 204 acknowledge termination; 404 (session
// already gone) and 405 (the server does not allow client termination) are
// treated as idempotent success so callers can always terminate. An empty
// session id is a no-op. The request shares the endpoint/SSRF/always-blocked
// checks and headers of RoundTrip.
func (t *HTTPTransport) TerminateSession(ctx context.Context, sessionID, protocolVersion string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	publicOnly, err := validateMCPRemoteConfig(t.Config)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.Config.EndpointURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create MCP session termination request: %w", err)
	}
	for key, value := range t.Config.Headers {
		httpReq.Header.Set(key, value)
	}
	httpReq.Header.Set("Mcp-Session-Id", sessionID)
	if protocolVersion != "" {
		httpReq.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	if t.Config.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+t.Config.APIKey)
	}
	client := pickMCPClient(publicOnly)
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("MCP session termination request failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusNotFound, http.StatusMethodNotAllowed:
		return nil
	default:
		return fmt.Errorf("MCP session termination returned HTTP %d", resp.StatusCode)
	}
}

// maybeSendMCPCancellation tells the server that an in-flight HTTP request
// was abandoned by its caller (context cancellation or deadline) or by an HTTP
// client / transport timeout. It is best effort and asynchronous: the caller
// returns immediately with its own error, cancellation is never sent for
// initialize, and the notification POST uses a short independent timeout so it
// cannot recurse into cancellation.
func maybeSendMCPCancellation(ctx context.Context, cause error, config MCPServerConfig, method string, requestID int64, sessionID, protocol string) {
	reason, abandoned := mcpAbandonedRequestReason(ctx, cause)
	if !abandoned || requestID == 0 || strings.TrimSpace(method) == "initialize" {
		return
	}
	go func() {
		cancelCtx, cancel := context.WithTimeout(context.Background(), mcpCancelTimeout)
		defer cancel()
		_, _, _ = postMCP(cancelCtx, config, mcpCancelledMethod, mcpCancelParams(requestID, reason), sessionID, protocol, true)
	}()
}

// errMCPSSEStreamReply stops ParseStream as soon as the matching JSON-RPC
// reply arrives; the stream may legally stay open after the response.
var errMCPSSEStreamReply = errors.New("mcp: SSE response received")

// readMCPSSEStreamPayload streams one SSE response body, delivering matching
// notifications/progress to onProgress (nil disables callbacks) while reading
// and returning the JSON-RPC reply payload for wantID. It is used for every
// HTTP 200 SSE response so a server that keeps the POST stream open after its
// reply cannot block the call. It mirrors decodeMCPSSEPayload's error
// classification and keeps the 10 MiB total body cap.
func readMCPSSEStreamPayload(body io.Reader, wantID int64, token json.RawMessage, onProgress func(ProgressNotification)) ([]byte, error) {
	tokenKey, tokenOK := progressTokenKey(token)
	var reply []byte
	var mismatch string
	sawReply := false
	sawEvent := false
	bounded := newMCPResponseLimitReader(body, mcpMaxResponseBytes)
	err := mcpssesub.ParseStream(bounded, mcpNotificationMaxLineBytes, func(ev mcpssesub.StreamEvent) error {
		sawEvent = true
		data := bytes.TrimSpace([]byte(ev.Data))
		if len(data) == 0 {
			return nil
		}
		var env struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			return nil
		}
		id := bytes.TrimSpace(env.ID)
		result := bytes.TrimSpace(env.Result)
		rpcErr := bytes.TrimSpace(env.Error)
		isReply := len(id) > 0 && string(id) != "null" && (len(result) > 0 || len(rpcErr) > 0)
		if !isReply {
			if onProgress != nil && tokenOK && strings.TrimSpace(env.Method) == mcpProgressMethod {
				if note, ok := parseProgressNotification(env.Params); ok {
					if noteKey, ok := progressTokenKey(note.ProgressToken); ok && noteKey == tokenKey {
						onProgress(note)
					}
				}
			}
			return nil
		}
		ok, got := mcpResponseIDMatches(env.ID, wantID)
		if !ok {
			// Mirror decodeMCPSSEPayload: record the mismatch and keep
			// scanning in case the matching reply follows in the stream.
			sawReply = true
			mismatch = got
			return nil
		}
		reply = append([]byte(nil), data...)
		return errMCPSSEStreamReply
	})
	if errors.Is(err, errMCPSSEStreamReply) && len(reply) > 0 {
		return reply, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read MCP response body: %w", err)
	}
	if len(reply) > 0 {
		return reply, nil
	}
	if sawReply {
		return nil, fmt.Errorf("failed to parse MCP JSON-RPC response: %w", fmt.Errorf("MCP JSON-RPC response id mismatch: got %s, want %d", mismatch, wantID))
	}
	if !sawEvent {
		return nil, fmt.Errorf("failed to parse MCP JSON-RPC response: %w", errors.New("no data field found in SSE stream"))
	}
	return nil, fmt.Errorf("failed to parse MCP JSON-RPC response: %w", fmt.Errorf("MCP JSON-RPC response for id %d not found in SSE stream", wantID))
}

// mcpResponseLimitReader bounds the total bytes read from a streamed SSE
// response, matching the buffered response cap. Exceeding the limit returns an
// explicit error instead of silently truncating.
type mcpResponseLimitReader struct {
	r         io.Reader
	remaining int64
	limit     int64
}

func newMCPResponseLimitReader(r io.Reader, limit int64) *mcpResponseLimitReader {
	return &mcpResponseLimitReader{r: r, remaining: limit, limit: limit}
}

func (l *mcpResponseLimitReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if l.remaining > 0 {
		if int64(len(p)) > l.remaining {
			p = p[:l.remaining]
		}
		n, err := l.r.Read(p)
		l.remaining -= int64(n)
		return n, err
	}
	var probe [1]byte
	n, err := l.r.Read(probe[:])
	if n > 0 {
		return 0, fmt.Errorf("MCP response exceeded %d bytes", l.limit)
	}
	return 0, err
}

// decodeMCPResponsePayload selects the JSON-RPC response payload from an HTTP
// response body. content-type decides JSON versus SSE and an unknown content
// type is sniffed. SSE streams may carry notifications and progress events;
// events without an id are skipped. When wantID is set, a reply with a
// different id is rejected. When wantID is nil the last JSON-RPC reply (or the
// last event data) is returned, preserving the shape of the legacy helper.
func decodeMCPResponsePayload(contentType string, raw []byte, wantID *int64) ([]byte, error) {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/event-stream") {
		return decodeMCPSSEPayload(raw, wantID)
	}
	if strings.Contains(ct, "application/json") {
		return decodeMCPJSONPayload(raw, wantID)
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, []byte("data:")) || bytes.HasPrefix(trimmed, []byte("event:")) {
		return decodeMCPSSEPayload(raw, wantID)
	}
	return decodeMCPJSONPayload(raw, wantID)
}

func decodeMCPJSONPayload(raw []byte, wantID *int64) ([]byte, error) {
	var env struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if wantID == nil {
		return raw, nil
	}
	if len(env.ID) == 0 || string(env.ID) == "null" {
		return nil, fmt.Errorf("MCP JSON-RPC response is missing an id (want %d)", *wantID)
	}
	if ok, got := mcpResponseIDMatches(env.ID, *wantID); !ok {
		return nil, fmt.Errorf("MCP JSON-RPC response id mismatch: got %s, want %d", got, *wantID)
	}
	return raw, nil
}

func decodeMCPSSEPayload(raw []byte, wantID *int64) ([]byte, error) {
	events := mcpssesub.ParseEvents(raw)
	if len(events) == 0 {
		return nil, fmt.Errorf("no data field found in SSE stream")
	}
	var lastData []byte
	var lastReply []byte
	var mismatch string
	sawReply := false
	for _, ev := range events {
		data := []byte(ev.Data)
		if len(bytes.TrimSpace(data)) == 0 {
			continue
		}
		var env struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			if wantID == nil {
				lastData = data
			}
			continue
		}
		isReply := len(env.ID) > 0 && string(env.ID) != "null" && (len(env.Result) > 0 || len(env.Error) > 0)
		if !isReply {
			if wantID == nil {
				lastData = data
			}
			continue
		}
		if wantID == nil {
			lastReply = data
			continue
		}
		ok, got := mcpResponseIDMatches(env.ID, *wantID)
		if ok {
			return data, nil
		}
		sawReply = true
		mismatch = got
		lastReply = data
	}
	if wantID != nil {
		if sawReply {
			return nil, fmt.Errorf("MCP JSON-RPC response id mismatch: got %s, want %d", mismatch, *wantID)
		}
		return nil, fmt.Errorf("MCP JSON-RPC response for id %d not found in SSE stream", *wantID)
	}
	if lastReply != nil {
		return lastReply, nil
	}
	if lastData != nil {
		return lastData, nil
	}
	return nil, fmt.Errorf("no data field found in SSE stream")
}

func mcpResponseIDMatches(raw json.RawMessage, want int64) (bool, string) {
	var got int64
	if err := json.Unmarshal(raw, &got); err != nil {
		return false, string(raw)
	}
	return got == want, fmt.Sprintf("%d", got)
}

// mcpResponsePayload is the legacy byte-slice view of the shared decoder,
// retained for existing callers and the response-payload fuzz test.
func mcpResponsePayload(contentType string, raw []byte) []byte {
	payload, err := decodeMCPResponsePayload(contentType, raw, nil)
	if err != nil {
		return raw
	}
	return payload
}

// mcpAlwaysBlockedHosts are hosts that must never be used as an MCP endpoint,
// regardless of PublicNetworkOnly. They are either cloud instance-metadata
// services or link-local addresses whose only purpose is infrastructure
// discovery.
var mcpAlwaysBlockedHosts = map[string]struct{}{
	"metadata":                 {},
	"metadata.google.internal": {},
	"metadata.goog":            {},
	"169.254.169.254":          {}, // AWS / Azure / OpenStack / DigitalOcean
	"100.100.100.200":          {}, // Alibaba Cloud
	"fd00:ec2::254":            {}, // AWS over IPv6
	"fd00:ec2::253":            {},
}

func mcpEndpointHost(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	return u.Hostname(), nil
}

// isAlwaysBlockedMCPHost reports whether host is a cloud-metadata or link-local
// destination. Applied to every MCP remote request as a floor that
// PublicNetworkOnly=false cannot lower.
func isAlwaysBlockedMCPHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.Trim(host, "[]"), "."))
	if h == "" {
		return true
	}
	if _, ok := mcpAlwaysBlockedHosts[h]; ok {
		return true
	}
	if strings.HasPrefix(h, "metadata.") && strings.HasSuffix(h, ".internal") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		// A DNS name is not blocked on its own; resolveMCPDialAddrs rejects it
		// if it resolves to a metadata address.
		return false
	}
	return isAlwaysBlockedMCPIP(ip)
}

// isAlwaysBlockedMCPIP reports whether a resolved address is a cloud-metadata
// or link-local destination. Loopback is deliberately allowed so that
// localhost MCP sidecars keep working.
func isAlwaysBlockedMCPIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		// 100.64.0.0/10 — CGNAT, which is where Alibaba Cloud metadata lives
		// (100.100.100.200) alongside 169.254.169.254 (link-local above).
		return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
	}
	// IPv6 unique-local (fc00::/7) — fd00:ec2::254 style endpoints.
	return ip.IsPrivate()
}

// resolveMCPDialAddrs resolves host into dialable addresses, refusing any
// cloud-metadata or link-local destination. Literal addresses are returned
// as-is. IPs are returned so callers can dial exactly what was validated,
// closing the DNS-rebinding window between check and connect.
func resolveMCPDialAddrs(ctx context.Context, host string) ([]net.IP, error) {
	h := strings.ToLower(strings.Trim(strings.Trim(host, "[]"), "."))
	if h == "" {
		return nil, fmt.Errorf("MCP endpoint host is empty")
	}
	if ip := net.ParseIP(h); ip != nil {
		if isAlwaysBlockedMCPIP(ip) {
			return nil, fmt.Errorf("MCP host %s is always blocked (cloud metadata or link-local)", h)
		}
		return []net.IP{ip}, nil
	}
	if isAlwaysBlockedMCPHost(h) {
		return nil, fmt.Errorf("MCP host %q is always blocked (cloud metadata)", h)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, h)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", h, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("resolve %s: no addresses", h)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		if isAlwaysBlockedMCPIP(addr.IP) {
			return nil, fmt.Errorf("MCP host %q resolves to blocked address %s", h, addr.IP)
		}
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

// assertMCPDialAllowed is the guard used by the private-network MCP transport
// and by its redirect policy.
func assertMCPDialAllowed(ctx context.Context, host string) error {
	_, err := resolveMCPDialAddrs(ctx, host)
	return err
}

// pickMCPClient returns the SSRF-safe client when the caller asks for public
// network only, and an isolated private-network client otherwise.
//
// The private-network mode still allows loopback / RFC1918 destinations
// (localhost MCP sidecars are a supported deployment) but it is NOT an
// unguarded http.Client:
//
//   - the environment proxy is ignored, so HTTP(S)_PROXY cannot be used to
//     reach an internal service the guard would otherwise have denied;
//   - every redirect target is re-validated;
//   - the dialer resolves the host itself and refuses cloud-metadata /
//     link-local / CGNAT addresses, then dials exactly the validated IP.
//
// Without the last two, the "always blocked" check on the initial URL alone
// was bypassable with a single 307 to 169.254.169.254 (found on 2026-09-09
// while re-reviewing the P0-6 fix).
// pickMCPClientTimeout returns a guarded client with the given overall
// timeout. A non-positive timeout disables the client-level cap; such a
// caller must bound the request with a context deadline instead.
func pickMCPClientTimeout(publicOnly bool, timeout time.Duration) *http.Client {
	if publicOnly {
		return websearch.NewPublicHTTPClient(timeout)
	}
	return newMCPPrivateClient(timeout)
}

func pickMCPClient(publicOnly bool) *http.Client {
	return pickMCPClientTimeout(publicOnly, 30*time.Second)
}

// pickMCPRequestClient returns the guarded client for one request that carries
// an explicit per-request timeout (Request.Timeout / CallOptions.Timeout).
// The request context already holds that deadline, which bounds the wait for
// response headers along with the whole call. The guarded clients' built-in
// response-header guard (15s public, 20s private) is cleared for such a
// request so a slow synchronous tool that writes its headers only when it
// finishes can run up to the caller's timeout instead of failing earlier with
// "timeout awaiting response headers". The dial, TLS, redirect and SSRF guards
// are unchanged.
func pickMCPRequestClient(publicOnly bool) *http.Client {
	client := pickMCPClientTimeout(publicOnly, 0)
	if tr, ok := client.Transport.(*http.Transport); ok && tr != nil {
		tr.ResponseHeaderTimeout = 0
	}
	return client
}

// NewPrivateHTTPClient is the exported form of newMCPPrivateClient (2026-09-09
// re-review). corelib/agentservice maintains a second MCP-over-HTTP stack
// (health probes and tools/call) that does not go through sendMCPRequest, so it
// must share this transport instead of building its own http.Client — otherwise
// the metadata guard only covers one of the two remote MCP code paths.
func NewPrivateHTTPClient(timeout time.Duration) *http.Client {
	return newMCPPrivateClient(timeout)
}

// IsAlwaysBlockedMCPHost is the exported form of isAlwaysBlockedMCPHost. It is
// a purely syntactic check: it never resolves DNS, so it is safe to call on
// every admission and every request. Name-to-address binding is enforced
// separately at dial time by newMCPPrivateClient.
func IsAlwaysBlockedMCPHost(host string) bool {
	return isAlwaysBlockedMCPHost(host)
}

// AssertDialAllowed is the exported form of assertMCPDialAllowed, so callers
// can pre-flight a user-supplied endpoint before issuing a request. It
// performs a DNS lookup; do not put it on a hot path.
func AssertDialAllowed(ctx context.Context, host string) error {
	return assertMCPDialAllowed(ctx, host)
}

// mcpPrivateResponseHeaderTimeout is the built-in response-header guard of
// the private guarded client (the public guarded client from websearch keeps
// its own 15s guard). pickMCPRequestClient clears the guard for requests that
// carry an explicit per-request timeout. A var so tests can shrink the guard
// and prove an explicit timeout is not cut short by it.
var mcpPrivateResponseHeaderTimeout = 20 * time.Second

func newMCPPrivateClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	pc := mcpPublicProxy.Get()
	var proxyFn func(*http.Request) (*url.URL, error)
	var proxyHostPort string
	if pc.Enabled {
		if rawURL := pc.ProxyURL(); rawURL != "" {
			if parsedProxy, err := url.Parse(rawURL); err == nil {
				proxyHostPort = pc.HostPort()
				proxyFn = func(req *http.Request) (*url.URL, error) {
					if req == nil || req.URL == nil {
						return nil, nil
					}
					targetHost := req.URL.Hostname()
					if isAlwaysBlockedMCPHost(targetHost) {
						return nil, fmt.Errorf("MCP host %q is blocked", targetHost)
					}
					if isLocalOrPrivateMCPHost(targetHost) || pc.ShouldBypass(req.URL.Host) {
						return nil, nil
					}
					return parsedProxy, nil
				}
			}
		}
	}
	transport := &http.Transport{
		Proxy: proxyFn,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if proxyHostPort != "" && strings.EqualFold(address, proxyHostPort) {
				return dialer.DialContext(ctx, network, address)
			}
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := resolveMCPDialAddrs(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("no dialable address for MCP host %s", host)
		},
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: mcpPrivateResponseHeaderTimeout,
		DisableCompression:    true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			host := req.URL.Hostname()
			if host == "" {
				return fmt.Errorf("MCP redirect target has no host")
			}
			if err := assertMCPDialAllowed(req.Context(), host); err != nil {
				return fmt.Errorf("refusing MCP redirect: %w", err)
			}
			return nil
		},
	}
}
