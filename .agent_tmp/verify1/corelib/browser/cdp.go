// Package browser provides a lightweight CDP (Chrome DevTools Protocol) client
// for browser automation. It connects to Chrome/Edge via the remote debugging port
// and exposes high-level operations (navigate, click, type, screenshot, etc.).
// Zero external dependencies beyond gorilla/websocket (already in go.mod).
package browser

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
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// CDPClient is a low-level Chrome DevTools Protocol client over WebSocket.
type CDPClient struct {
	conn            *websocket.Conn
	mu              sync.Mutex
	nextID          atomic.Int64
	pending         map[int64]chan json.RawMessage
	pendMu          sync.Mutex
	events          chan CDPEvent
	closed          chan struct{}
	closeErr        error
	stopPing        chan struct{} // signals the keepalive goroutine to stop
	closeOnce       sync.Once     // ensures closed channel is closed exactly once
	closeEventsOnce sync.Once     // ensures events channel is closed exactly once
	// lastDriveAt is when this client last put a navigation command on the
	// wire. A beforeunload opening right after one answers itself: the
	// automation itself chose to leave the page.
	lastDriveAt atomic.Int64
}

// CDPEvent is a CDP event pushed by the browser.
type CDPEvent struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// TargetDomainEvent is a lightweight structured Target.* event.
type TargetDomainEvent struct {
	TargetInfo *TargetInfo `json:"target_info,omitempty"`
	TargetID   string      `json:"target_id,omitempty"`
	Type       string      `json:"type,omitempty"`
}

// NetworkDomainEvent is a lightweight structured Network.* event.
type NetworkDomainEvent struct {
	RequestID string `json:"request_id,omitempty"`
	Method    string `json:"method,omitempty"`
	URL       string `json:"url,omitempty"`
	Status    int    `json:"status,omitempty"`
}

// ConsoleDomainEvent is a lightweight structured Runtime console event.
type ConsoleDomainEvent struct {
	Type string   `json:"type,omitempty"`
	Text []string `json:"text,omitempty"`
}

// cdpError holds a CDP protocol error.
type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// cdpMessage is used for initial parsing to distinguish responses from events.
type cdpMessage struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *cdpError       `json:"error"`
	Params json.RawMessage `json:"params"`
}

// DiscoverTargets queries the /json endpoint to find debuggable page targets.
func DiscoverTargets(cdpHTTP string) ([]TargetInfo, error) {
	return DiscoverTargetsContext(context.Background(), cdpHTTP)
}

// DiscoverTargetsContext is the cancellation-aware form used by bounded
// operations such as browser search. The legacy wrapper remains for callers
// that do not own a context.
func DiscoverTargetsContext(ctx context.Context, cdpHTTP string) ([]TargetInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client := cdpHTTPClient(5 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cdpHTTP+"/json", nil)
	if err != nil {
		return nil, fmt.Errorf("discover targets: %w", err)
	}
	setCDPGateAuth(req)
	useCDPChromeHost(req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("discover targets: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read targets: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discover targets: unexpected HTTP %s body_len=%d", resp.Status, len(body))
	}
	var targets []TargetInfo
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, fmt.Errorf("parse targets: %w body_len=%d", err, len(body))
	}
	for i := range targets {
		targets[i].WebSocketDebugURL = cdpSocketOnEndpoint(cdpHTTP, targets[i].WebSocketDebugURL)
	}
	return targets, nil
}

// cdpSocketOnEndpoint points Chrome's debugger socket at the address we
// actually reached. Inside the desktop container Chrome advertises
// 127.0.0.1. Dialing that address opens a different browser, and the website
// login stays in the one the person just used. The desktop gate token in the
// endpoint's userinfo is copied onto this URL so the dial can authorize.
func cdpSocketOnEndpoint(cdpHTTP, wsURL string) string {
	wsURL = strings.TrimSpace(wsURL)
	if wsURL == "" {
		return ""
	}
	base, err := url.Parse(strings.TrimSpace(cdpHTTP))
	if err != nil || base.Host == "" {
		return wsURL
	}
	parsed, err := url.Parse(wsURL)
	if err != nil || parsed.Host == "" || parsed.Path == "" {
		return wsURL
	}
	switch strings.ToLower(base.Scheme) {
	case "https", "wss":
		parsed.Scheme = "wss"
	default:
		parsed.Scheme = "ws"
	}
	parsed.Host = base.Host
	parsed.User = base.User
	// A tunnel URL is scheme://host/v1/desktops/tunnel/<key>/cdp. Chrome's
	// debugger socket is only /devtools/..., so without this join the path
	// prefix is dropped and the websocket never reaches the tunnel.
	// An empty path, or "/", stays as Chrome advertised it.
	basePath := base.EscapedPath()
	if basePath != "" && basePath != "/" && parsed.Path != "" {
		if !strings.HasPrefix(parsed.Path, "/") {
			parsed.Path = "/" + parsed.Path
		}
		prefix := strings.TrimRight(basePath, "/")
		if parsed.Path != prefix && !strings.HasPrefix(parsed.Path, prefix+"/") {
			parsed.Path = prefix + parsed.Path
		}
		parsed.RawPath = ""
	}
	return parsed.String()
}

// gateToken is the desktop gate secret stored as URL userinfo password.
func gateToken(user *url.Userinfo) string {
	if user == nil {
		return ""
	}
	token, _ := user.Password()
	return token
}

// bearerFromEndpoint extracts the gate token stored as URL userinfo.
func bearerFromEndpoint(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return ""
	}
	return gateToken(parsed.User)
}

// setCDPGateAuth copies the endpoint userinfo into the Bearer header the
// desktop gate checks. net/http would otherwise send that userinfo as Basic,
// and the gate rejects it.
func setCDPGateAuth(req *http.Request) {
	if req == nil || req.URL == nil {
		return
	}
	if token := gateToken(req.URL.User); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

// cdpDialContext overrides the TCP dial for CDP HTTP and the debugger
// websocket. Production leaves it nil. Tests point a named desktop host at
// a local listener.
var cdpDialContext func(ctx context.Context, network, addr string) (net.Conn, error)

func cdpHTTPClient(timeout time.Duration) *http.Client {
	client := &http.Client{Timeout: timeout}
	if cdpDialContext != nil {
		client.Transport = &http.Transport{DialContext: cdpDialContext}
	}
	return client
}

// useCDPChromeHost makes Chromium accept a direct published-port request.
// Its DevTools server returns HTTP 500 when Host is a DNS name, with the
// body "Host header is specified and is not an IP address or localhost."
// The TCP dial stays on the published name. Only the header becomes
// 127.0.0.1 with the same port. A /v1/desktops/tunnel path is not rewritten:
// nginx selects the vhost by Host, and desktopd sets an IP Host on the hop
// that reaches Chromium. cdpSocketOnEndpoint puts the published host back
// before the next dial.
func useCDPChromeHost(req *http.Request) {
	if req == nil || req.URL == nil {
		return
	}
	if host := cdpChromeHost(req.URL.String()); host != "" {
		req.Host = host
	}
}

// cdpChromeHost is the Host value Chromium accepts for a named endpoint.
// An IP address or localhost is already accepted, so the result is empty
// and the caller keeps the header Go would send.
func cdpChromeHost(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Hostname() == "" || cdpHostIsLocal(parsed.Hostname()) {
		return ""
	}
	// The next hop is nginx, desktopd, or Hub's ticket relay, not Chromium.
	// Rewriting Host to 127.0.0.1 would miss that vhost. The tunnel sets an
	// IP Host on the hop that actually reaches Chrome.
	path := parsed.EscapedPath()
	if strings.Contains(path, "/v1/desktops/tunnel/") || strings.Contains(path, "/api/v1/desktop-cdp/") {
		return ""
	}
	port := parsed.Port()
	if port == "" {
		switch strings.ToLower(parsed.Scheme) {
		case "https", "wss":
			port = "443"
		default:
			port = "80"
		}
	}
	return "127.0.0.1:" + port
}

func cdpHostIsLocal(hostname string) bool {
	switch strings.ToLower(hostname) {
	case "localhost", "localhost.localdomain", "localhost6", "localhost6.localdomain6":
		return true
	}
	return net.ParseIP(hostname) != nil
}

// cdpDialTarget splits a debugger socket into the URL gorilla can dial and
// the gate token for the Authorization header. A ws URL that still has
// userinfo never leaves this process: gorilla returns "malformed ws or wss URL".
// CDPDialTarget splits a debugger socket into the URL a client can dial and
// the gate token for the Authorization header. Acceptance uses this for an
// in-container browser and does not send the userinfo to the dialer.
func CDPDialTarget(wsURL string) (dialURL, token string) {
	return cdpDialTarget(wsURL)
}

func cdpDialTarget(wsURL string) (dialURL, token string) {
	trimmed := strings.TrimSpace(wsURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User == nil {
		return trimmed, ""
	}
	token = gateToken(parsed.User)
	parsed.User = nil
	return parsed.String(), token
}

// TargetInfo describes a browser target (page, worker, etc.).
type TargetInfo struct {
	ID                string `json:"id"`
	Type              string `json:"type"`
	Title             string `json:"title"`
	URL               string `json:"url"`
	WebSocketDebugURL string `json:"webSocketDebuggerUrl"`
}

// cdpEventBufferSize is the CDP event channel capacity. It is a var (not a
// const) so tests can shrink it to exercise buffer-full delivery paths.
var cdpEventBufferSize = 256

// ConnectCDP connects to a CDP WebSocket endpoint.
func ConnectCDP(wsURL string) (*CDPClient, error) {
	return connectCDP(wsURL, 10*time.Second)
}

func connectCDP(wsURL string, handshake time.Duration) (*CDPClient, error) {
	if handshake <= 0 {
		handshake = 10 * time.Second
	}
	dialer := websocket.Dialer{HandshakeTimeout: handshake}
	if cdpDialContext != nil {
		dialer.NetDialContext = cdpDialContext
	}
	dialURL, token := cdpDialTarget(wsURL)
	headers := http.Header{}
	if token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	// Same Host rule as discovery. A DNS name on the upgrade is the same
	// HTTP 500, so the page socket never opens.
	if host := cdpChromeHost(wsURL); host != "" {
		headers["Host"] = []string{host}
	}
	conn, _, err := dialer.Dial(dialURL, headers)
	if err != nil {
		return nil, fmt.Errorf("cdp dial: %w", err)
	}
	c := &CDPClient{
		conn:     conn,
		pending:  make(map[int64]chan json.RawMessage),
		events:   make(chan CDPEvent, cdpEventBufferSize),
		closed:   make(chan struct{}),
		stopPing: make(chan struct{}),
	}
	go c.readLoop()
	go c.keepAlive()
	return c, nil
}

// IsAlive reports whether the CDP websocket is still open and can answer a
// cheap Browser.getVersion probe. Do not call this while holding session
// mutexes; use isClosed() for a non-blocking snapshot.
func (c *CDPClient) IsAlive() bool {
	if c == nil || c.isClosed() {
		return false
	}
	_, err := c.Send("Browser.getVersion", nil, 2*time.Second)
	return err == nil
}

func (c *CDPClient) isClosed() bool {
	if c == nil {
		return true
	}
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

// keepAlive sends periodic WebSocket pings to prevent idle disconnection.
// Runs until the connection is closed or stopPing is signalled.
func (c *CDPClient) keepAlive() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.mu.Lock()
			err := c.conn.WriteControl(
				websocket.PingMessage, nil,
				time.Now().Add(5*time.Second),
			)
			c.mu.Unlock()
			if err != nil {
				// Ping failed — connection is dead, let readLoop handle cleanup.
				return
			}
		case <-c.stopPing:
			return
		case <-c.closed:
			return
		}
	}
}

// Send sends a CDP command and waits for the response (up to timeout).
// unobservedOutcomeError marks a command that reached the browser but whose
// answer never came back. It wraps the underlying error rather than replacing
// it so every existing message and log line stays exactly as it was.
type unobservedOutcomeError struct{ err error }

func (e *unobservedOutcomeError) Error() string { return e.err.Error() }

func (e *unobservedOutcomeError) Unwrap() error { return e.err }

func outcomeUnobserved(err error) error {
	if err == nil {
		return nil
	}
	return &unobservedOutcomeError{err: err}
}

// driveCommand reports whether the method is itself a navigation command.
// Input events are deliberately NOT driving evidence, however much they look
// like intent: editing a page means constant clicking (focus) and typing,
// and any site-initiated redirect within the window would then auto-accept
// the beforeunload and lose the content that dialog protects — the exact
// disaster direction. A click or Enter whose handler navigates is rare and
// ambiguous; the right answer there is the grace-then-cancel fallback plus
// the surfaced dialog, which lets the model accept deliberately through the
// dialog action. Only an explicit navigation command is the automation
// saying "leave this page" — that beforeunload is accepted at once, or every
// navigation away from a dirty page would freeze six seconds and then be
// blocked anyway.
func driveCommand(method string, params interface{}) bool {
	switch method {
	case "Page.navigate", "Page.reload":
		return true
	}
	return false
}

// DrivenWithin reports whether this client put a navigation command on the
// wire within d. It is the attribution a JavaScript dialog decision needs: a
// beforeunload following the automation's own navigation is the automation
// leaving on purpose.
func (c *CDPClient) DrivenWithin(d time.Duration) bool {
	at := c.lastDriveAt.Load()
	return at != 0 && time.Since(time.UnixMilli(at)) < d
}

// IsOutcomeUnobserved reports whether a command was written to the browser
// without a readable answer, leaving any effect it carried neither confirmed
// nor ruled out.
//
// Only this package can separate the two sides of the write, and the text
// cannot: "cdp connection closed" names both a connection that was already
// gone before the command was serialized and one that died while the answer
// was in flight. Those are opposite facts. A caller that guesses from the
// string will eventually call a dispatched navigation a definite failure,
// which tells the model nothing happened and invites it to repeat an effect
// that may already hold.
func IsOutcomeUnobserved(err error) bool {
	var unobserved *unobservedOutcomeError
	return errors.As(err, &unobserved)
}

func (c *CDPClient) Send(method string, params interface{}, timeout time.Duration) (json.RawMessage, error) {
	return c.SendOn("", method, params, timeout)
}

// SendOn sends a CDP command on an attached flattened target session.
func (c *CDPClient) SendOn(sessionID, method string, params interface{}, timeout time.Duration) (json.RawMessage, error) {
	// Early exit if connection is already closed.
	select {
	case <-c.closed:
		return nil, fmt.Errorf("cdp connection closed")
	default:
	}

	id := c.nextID.Add(1)

	msg := map[string]interface{}{
		"id":     id,
		"method": method,
	}
	if params != nil {
		msg["params"] = params
	}
	if sessionID != "" {
		msg["sessionId"] = sessionID
	}

	ch := make(chan json.RawMessage, 1)
	c.pendMu.Lock()
	c.pending[id] = ch
	c.pendMu.Unlock()

	defer func() {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
	}()

	data, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("marshal cdp: %w", err)
	}

	c.mu.Lock()
	err = c.conn.WriteMessage(websocket.TextMessage, data)
	c.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("write cdp: %w", err)
	}
	if driveCommand(method, msg["params"]) {
		c.lastDriveAt.Store(time.Now().UnixMilli())
	}

	// Past this point the command is on the wire. Losing the answer is no
	// longer the same fact as never having sent it: the browser may have
	// carried the command out regardless.
	select {
	case result := <-ch:
		// Check for CDP protocol error encoded by readLoop.
		if isCDPProtocolError(result) {
			return nil, parseCDPProtocolError(result)
		}
		return result, nil
	case <-time.After(timeout):
		return nil, outcomeUnobserved(fmt.Errorf("cdp timeout: %s (id=%d)", method, id))
	case <-c.closed:
		return nil, outcomeUnobserved(fmt.Errorf("cdp connection closed"))
	}
}

// isCDPProtocolError checks if a result from readLoop is a CDP protocol error.
func isCDPProtocolError(result json.RawMessage) bool {
	// Fast check: sentinel marker must be in the first portion of the JSON.
	n := len(result)
	if n < 20 {
		return false
	}
	if n > 40 {
		n = 40
	}
	return bytes.Contains(result[:n], []byte(`"__cdp_error__"`))
}

// parseCDPProtocolError extracts the error message from a CDP protocol error.
func parseCDPProtocolError(result json.RawMessage) error {
	var payload struct {
		Error string `json:"error"`
		Code  int    `json:"code"`
	}
	if err := json.Unmarshal(result, &payload); err != nil {
		return fmt.Errorf("cdp protocol error (unparsable)")
	}
	return fmt.Errorf("cdp error %d: %s", payload.Code, payload.Error)
}

// Events returns the channel for receiving CDP events.
func (c *CDPClient) Events() <-chan CDPEvent {
	if c == nil {
		return nil
	}
	return c.events
}

// Close closes the WebSocket connection.
func (c *CDPClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.closed:
		return c.closeErr
	default:
	}
	// Stop keepalive goroutine first.
	select {
	case <-c.stopPing:
	default:
		close(c.stopPing)
	}
	c.closeErr = c.conn.Close()
	log.Printf("[browser] CDP websocket close err=%v", c.closeErr)
	c.closeOnce.Do(func() { close(c.closed) })
	return c.closeErr
}

func parseTargetDomainEvent(method string, params json.RawMessage) *TargetDomainEvent {
	if params == nil {
		return nil
	}
	var payload struct {
		TargetInfo *TargetInfo `json:"targetInfo,omitempty"`
		TargetID   string      `json:"targetId,omitempty"`
		Type       string      `json:"type,omitempty"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return nil
	}
	return &TargetDomainEvent{TargetInfo: payload.TargetInfo, TargetID: payload.TargetID, Type: payload.Type}
}

func parseNetworkDomainEvent(method string, params json.RawMessage) *NetworkDomainEvent {
	if params == nil {
		return nil
	}
	var payload struct {
		RequestID string `json:"requestId,omitempty"`
		Request   struct {
			Method string `json:"method,omitempty"`
			URL    string `json:"url,omitempty"`
		} `json:"request,omitempty"`
		Response struct {
			Status int `json:"status,omitempty"`
		} `json:"response,omitempty"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return nil
	}
	return &NetworkDomainEvent{RequestID: payload.RequestID, Method: payload.Request.Method, URL: payload.Request.URL, Status: payload.Response.Status}
}

func parseConsoleDomainEvent(method string, params json.RawMessage) *ConsoleDomainEvent {
	if params == nil {
		return nil
	}
	var payload struct {
		Type string `json:"type,omitempty"`
		Args []struct {
			Value interface{} `json:"value,omitempty"`
		} `json:"args,omitempty"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return nil
	}
	out := &ConsoleDomainEvent{Type: payload.Type, Text: []string{}}
	for _, arg := range payload.Args {
		out.Text = append(out.Text, fmt.Sprint(arg.Value))
	}
	return out
}

// isCriticalCDPEvent reports whether an event drives session lifecycle or
// navigation tracking and therefore must not be silently dropped when the
// event buffer is full.
func isCriticalCDPEvent(method string) bool {
	if strings.HasPrefix(method, "Target.") {
		return true
	}
	switch method {
	case "Inspector.detached",
		"Page.frameNavigated",
		"Page.frameStartedNavigating",
		"Page.loadEventFired",
		"Page.fileChooserOpened":
		return true
	}
	return false
}

func (c *CDPClient) readLoop() {
	defer func() {
		// Signal closure. closeOnce guarantees exactly-once semantics even
		// if Close() and readLoop race (conn.Close() can cause ReadMessage
		// to error out and readLoop to exit its defer concurrently with
		// Close() executing close(c.closed)).
		c.closeOnce.Do(func() { close(c.closed) })
		// Close events channel so any goroutine selecting on Events() will
		// unblock and observe ok=false. This prevents event pump goroutine
		// leaks when the CDP connection dies and a new one is established.
		c.closeEventsOnce.Do(func() { close(c.events) })
	}()
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			log.Printf("[CDP] bad message: %v", err)
			continue
		}
		if msg.ID > 0 {
			// Response to a command.
			c.pendMu.Lock()
			ch, ok := c.pending[msg.ID]
			c.pendMu.Unlock()
			if ok {
				if msg.Error != nil {
					// CDP protocol error: encode as a sentinel JSON value that
					// Send() can detect and convert to a Go error. The prefix
					// allows Send() to distinguish errors from valid results.
					errJSON, _ := json.Marshal(map[string]interface{}{
						"__cdp_error__": true,
						"error":         msg.Error.Message,
						"code":          msg.Error.Code,
					})
					ch <- json.RawMessage(errJSON)
				} else {
					ch <- msg.Result
				}
			}
		} else if msg.Method != "" {
			// Event.
			_ = parseTargetDomainEvent(msg.Method, msg.Params)
			_ = parseNetworkDomainEvent(msg.Method, msg.Params)
			_ = parseConsoleDomainEvent(msg.Method, msg.Params)
			event := CDPEvent{Method: msg.Method, Params: msg.Params}
			if isCriticalCDPEvent(msg.Method) {
				// Lifecycle events (target destroyed/detached, navigations)
				// drive the auto-recovery logic — losing one to a full
				// buffer leaves IsTargetAlive() stuck on true. Block briefly
				// instead of dropping outright.
				select {
				case c.events <- event:
				case <-c.closed:
					return
				case <-time.After(100 * time.Millisecond):
					log.Printf("[CDP] dropping critical event %s: event buffer full", msg.Method)
				}
			} else {
				select {
				case c.events <- event:
				default:
					// Drop if buffer full.
				}
			}
		}
	}
}

// CloseTargetHTTP closes one page through the DevTools HTTP endpoint.
func CloseTargetHTTP(ctx context.Context, cdpHTTP, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cdpHTTP+"/json/close/"+id, nil)
	if err != nil {
		return err
	}
	setCDPGateAuth(req)
	useCDPChromeHost(req)
	resp, err := cdpHTTPClient(3 * time.Second).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
