package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// testRPCID returns the raw JSON id from a JSON-RPC request body so test
// servers can echo it back, as the protocol requires.
func testRPCID(body []byte) string {
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(body, &req); err != nil || len(req.ID) == 0 || string(req.ID) == "null" {
		return "0"
	}
	return string(req.ID)
}

// TestPostMCPSelectsResponseByIDAcrossSSENotifications verifies that an SSE
// response may carry progress/notification events around the JSON-RPC reply
// and only the reply matching the request id is returned.
func TestPostMCPSelectsResponseByIDAcrossSSENotifications(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":10}}\n\n")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"ping\"}]}}\n\n", testRPCID(body))
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{}}\n\n")
	}))
	defer srv.Close()

	raw, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !strings.Contains(string(raw), "\"ping\"") {
		t.Fatalf("result = %s", raw)
	}
}

func TestPostMCPRejectsMismatchedResponseID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s0,"result":{}}`, testRPCID(body))
	}))
	defer srv.Close()

	_, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/list", nil)
	if err == nil || !strings.Contains(err.Error(), "id mismatch") {
		t.Fatalf("err = %v, want id mismatch", err)
	}
}

func TestPostMCPRejectsMissingResponseID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","result":{}}`)
	}))
	defer srv.Close()

	_, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/list", nil)
	if err == nil || !strings.Contains(err.Error(), "missing an id") {
		t.Fatalf("err = %v, want missing id", err)
	}
}

func TestPostMCPRejectsSSEResponseWithWrongID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s0,\"result\":{}}\n\n", testRPCID(body))
	}))
	defer srv.Close()

	_, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/list", nil)
	if err == nil || !strings.Contains(err.Error(), "id mismatch") {
		t.Fatalf("err = %v, want id mismatch", err)
	}
}

func TestPostMCPRejectsSSEStreamWithoutReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
	}))
	defer srv.Close()

	_, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/list", nil)
	if err == nil || !strings.Contains(err.Error(), "not found in SSE stream") {
		t.Fatalf("err = %v, want missing SSE reply", err)
	}
}

// TestPostMCPHandlesLargeSSEEvent guards the old 64 KiB bufio.Scanner cap:
// a single data: line above 64 KiB must arrive intact.
func TestPostMCPHandlesLargeSSEEvent(t *testing.T) {
	large := strings.Repeat("x", 150*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":{\"text\":\"%s\"}}}\n\n", testRPCID(body), large)
	}))
	defer srv.Close()

	raw, err := sendMCPRequest(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}, "tools/call", map[string]any{"name": "big"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(raw) <= 64*1024 || !strings.Contains(string(raw), large) {
		t.Fatalf("large SSE payload truncated: len=%d", len(raw))
	}
}

func TestMCPHandshakeNegotiatesLatestProtocolVersion(t *testing.T) {
	var sawInitVersion, sawNoticeVersion, sawListVersion, sawListSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		method, _ := req["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			if params, ok := req["params"].(map[string]any); ok {
				sawInitVersion, _ = params["protocolVersion"].(string)
			}
			w.Header().Set("Mcp-Session-Id", "sess-latest")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"latest","version":"1.0"}}}`, testRPCID(body))
		case "notifications/initialized":
			sawNoticeVersion = r.Header.Get("MCP-Protocol-Version")
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			sawListVersion = r.Header.Get("MCP-Protocol-Version")
			sawListSession = r.Header.Get("Mcp-Session-Id")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"ping"}]}}`, testRPCID(body))
		default:
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	tools, err := ListToolEntries(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	if err != nil {
		t.Fatalf("ListToolEntries: %v", err)
	}
	if len(tools) != 1 || tools[0].ToolName != "ping" {
		t.Fatalf("tools = %#v", tools)
	}
	if sawInitVersion != "2025-11-25" {
		t.Fatalf("initialize protocolVersion = %q, want 2025-11-25", sawInitVersion)
	}
	if sawNoticeVersion != "2025-11-25" || sawListVersion != "2025-11-25" {
		t.Fatalf("protocol headers notice=%q list=%q, want 2025-11-25", sawNoticeVersion, sawListVersion)
	}
	if sawListSession != "sess-latest" {
		t.Fatalf("tools/list session = %q, want sess-latest", sawListSession)
	}
}

func TestMCPHandshakeRejectsUnknownProtocolVersion(t *testing.T) {
	var requests, notifications atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		requests.Add(1)
		if method, _ := req["method"].(string); method == "notifications/initialized" {
			notifications.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2099-01-01"}}`, testRPCID(body))
	}))
	defer srv.Close()

	_, err := ListToolEntries(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	if err == nil || !strings.Contains(err.Error(), "unsupported protocol version") {
		t.Fatalf("err = %v, want unsupported protocol version", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want 1 (no retry for an unknown server revision)", requests.Load())
	}
	if notifications.Load() != 0 {
		t.Fatalf("notifications = %d, want 0", notifications.Load())
	}
}

func TestMCPHandshakeFailsWhenInitializedNotificationFails(t *testing.T) {
	var sawList atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		method, _ := req["method"].(string)
		switch method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-note-fail")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18"}}`, testRPCID(body))
		case "notifications/initialized":
			http.Error(w, "notification rejected", http.StatusInternalServerError)
		case "tools/list":
			sawList.Store(true)
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	_, err := ListToolEntries(context.Background(), MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	if err == nil || !strings.Contains(err.Error(), "notifications/initialized failed") {
		t.Fatalf("err = %v, want initialized notification failure", err)
	}
	if sawList.Load() {
		t.Fatal("tools/list ran after a failed initialized notification")
	}
}

func TestHTTPTransportRoundTripNotifyAndClose(t *testing.T) {
	var sawSession, sawProtocol string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		method, _ := req["method"].(string)
		sawSession = r.Header.Get("Mcp-Session-Id")
		sawProtocol = r.Header.Get("MCP-Protocol-Version")
		if method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"echo"}]}}`, testRPCID(body))
	}))
	defer srv.Close()

	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	resp, err := tr.RoundTrip(context.Background(), Request{
		Method:          "tools/list",
		Params:          map[string]any{},
		SessionID:       "sess-tr",
		ProtocolVersion: "2025-11-25",
	})
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if !strings.Contains(string(resp.Result), "echo") {
		t.Fatalf("result = %s", resp.Result)
	}
	if sawSession != "sess-tr" || sawProtocol != "2025-11-25" {
		t.Fatalf("headers session=%q protocol=%q", sawSession, sawProtocol)
	}
	if err := tr.Notify(context.Background(), Notification{
		Method:          "notifications/initialized",
		SessionID:       "sess-tr",
		ProtocolVersion: "2025-11-25",
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

type deleteCapture struct {
	method, session, protocol, auth, custom string
}

func TestHTTPTransportTerminateSession(t *testing.T) {
	captures := make(chan deleteCapture, 8)
	var status atomic.Int64
	status.Store(http.StatusNoContent)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captures <- deleteCapture{
			method:   r.Method,
			session:  r.Header.Get("Mcp-Session-Id"),
			protocol: r.Header.Get("MCP-Protocol-Version"),
			auth:     r.Header.Get("Authorization"),
			custom:   r.Header.Get("X-Trace"),
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()

	tr := NewHTTPTransport(MCPServerConfig{
		EndpointURL: srv.URL,
		Transport:   "streamable-http",
		Headers:     map[string]string{"X-Trace": "abc", "Mcp-Session-Id": "stale"},
		APIKey:      "secret-key",
	})
	for _, code := range []int{http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusNotFound, http.StatusMethodNotAllowed} {
		status.Store(int64(code))
		if err := tr.TerminateSession(context.Background(), "sess-del", "2025-11-25"); err != nil {
			t.Fatalf("status %d: TerminateSession: %v", code, err)
		}
		cap := <-captures
		if cap.method != http.MethodDelete || cap.session != "sess-del" || cap.protocol != "2025-11-25" || cap.auth != "Bearer secret-key" || cap.custom != "abc" {
			t.Fatalf("status %d: DELETE capture = %+v", code, cap)
		}
	}

	status.Store(http.StatusInternalServerError)
	if err := tr.TerminateSession(context.Background(), "sess-del", "2025-11-25"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("500 err = %v, want HTTP 500", err)
	}
	<-captures

	if err := tr.TerminateSession(context.Background(), "   ", "2025-11-25"); err != nil {
		t.Fatalf("empty session TerminateSession: %v", err)
	}
	select {
	case cap := <-captures:
		t.Fatalf("empty session id sent a request: %+v", cap)
	default:
	}

	blocked := NewHTTPTransport(MCPServerConfig{EndpointURL: "http://169.254.169.254/mcp", Transport: "streamable-http"})
	if err := blocked.TerminateSession(context.Background(), "sess-del", "2025-11-25"); err == nil || !strings.Contains(err.Error(), "always blocked") {
		t.Fatalf("blocked endpoint TerminateSession err = %v", err)
	}
}

func TestHTTPTransportOpenNotificationStreamDispatchesAndReconnects(t *testing.T) {
	large := strings.Repeat("z", 80*1024)
	type getCapture struct {
		method, accept, session, protocol, auth, lastEventID string
	}
	captures := make(chan getCapture, 4)
	var gets atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := gets.Add(1)
		captures <- getCapture{
			method:      r.Method,
			accept:      r.Header.Get("Accept"),
			session:     r.Header.Get("Mcp-Session-Id"),
			protocol:    r.Header.Get("MCP-Protocol-Version"),
			auth:        r.Header.Get("Authorization"),
			lastEventID: r.Header.Get("Last-Event-ID"),
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if n == 1 {
			_, _ = io.WriteString(w, ": keepalive\n\n")
			_, _ = io.WriteString(w, "event: message\nid: 7\nretry: 10\ndata: {\"jsonrpc\":\"2.0\",\ndata: \"method\":\"notifications/message\",\ndata: \"params\":{\"level\":\"info\",\"data\":\"hello\"}}\n\n")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":null,\"method\":\"notifications/progress\",\"params\":{\"progress\":50}}\n\n")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"blob\":\""+large+"\"}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		_, _ = io.WriteString(w, "event: message\nid: 8\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/resources/updated\",\"params\":{\"uri\":\"file:///tmp/a\"}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	tr := NewHTTPTransport(MCPServerConfig{
		EndpointURL: srv.URL,
		Transport:   "streamable-http",
		APIKey:      "sse-key",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got []ServerNotification
	err := tr.OpenNotificationStream(ctx, "sess-sse", "2025-11-25", func(note ServerNotification) error {
		got = append(got, note)
		if len(got) == 4 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenNotificationStream err = %v, want context.Canceled", err)
	}
	if len(got) != 4 {
		t.Fatalf("notifications = %d (%+v), want 4", len(got), got)
	}
	if got[0].Method != "notifications/message" || !strings.Contains(string(got[0].Params), `"hello"`) {
		t.Fatalf("notification[0] = %+v params=%s", got[0], got[0].Params)
	}
	if got[1].Method != "notifications/progress" || !strings.Contains(string(got[1].Params), `"progress":50`) {
		t.Fatalf("notification[1] = %+v params=%s", got[1], got[1].Params)
	}
	if got[2].Method != "notifications/progress" || len(got[2].Params) <= 80*1024 || !strings.Contains(string(got[2].Params), large) {
		t.Fatalf("large notification truncated: method=%q len=%d", got[2].Method, len(got[2].Params))
	}
	if got[3].Method != "notifications/resources/updated" || !strings.Contains(string(got[3].Params), "file:///tmp/a") {
		t.Fatalf("notification[3] = %+v params=%s", got[3], got[3].Params)
	}
	c1 := <-captures
	if c1.method != http.MethodGet || !strings.Contains(c1.accept, "text/event-stream") || c1.session != "sess-sse" || c1.protocol != "2025-11-25" || c1.auth != "Bearer sse-key" || c1.lastEventID != "" {
		t.Fatalf("first GET capture = %+v", c1)
	}
	c2 := <-captures
	if c2.lastEventID != "7" || c2.session != "sess-sse" || c2.protocol != "2025-11-25" {
		t.Fatalf("reconnect GET capture = %+v, want Last-Event-ID 7", c2)
	}
	if gets.Load() != 2 {
		t.Fatalf("GET requests = %d, want 2", gets.Load())
	}
}

func TestHTTPTransportOpenNotificationStreamIgnoresNonNotificationsAndStopsOnHandlerError(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":11,\"method\":\"sampling/createMessage\",\"params\":{}}\n\n")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":12,\"result\":{\"ok\":true}}\n\n")
		_, _ = io.WriteString(w, "data: not-json\n\n")
		_, _ = io.WriteString(w, "event: ping\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/custom\"}\n\n")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"stop\"}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	stopErr := errors.New("stop stream")
	var calls atomic.Int64
	err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}).OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(note ServerNotification) error {
		calls.Add(1)
		if note.Method != "notifications/message" || !strings.Contains(string(note.Params), `"stop"`) {
			t.Errorf("unexpected notification %+v params=%s", note, note.Params)
		}
		return stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("err = %v, want wrapped handler error", err)
	}
	var handlerErr *mcpNotificationHandlerError
	if !errors.As(err, &handlerErr) {
		t.Fatalf("err = %v, want *mcpNotificationHandlerError", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want 1 (no reconnect after handler error)", requests.Load())
	}
}

func TestHTTPTransportOpenNotificationStreamErrors(t *testing.T) {
	t.Run("405 unsupported", func(t *testing.T) {
		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.Error(w, "not allowed", http.StatusMethodNotAllowed)
		}))
		defer srv.Close()
		err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}).
			OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(ServerNotification) error { return nil })
		if !errors.Is(err, ErrNotificationStreamUnsupported) {
			t.Fatalf("405 err = %v, want ErrNotificationStreamUnsupported", err)
		}
		if requests.Load() != 1 {
			t.Fatalf("405 requests = %d, want 1", requests.Load())
		}
	})

	t.Run("404 stale session is not retried", func(t *testing.T) {
		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.Error(w, "gone", http.StatusNotFound)
		}))
		defer srv.Close()
		err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}).
			OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(ServerNotification) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
			t.Fatalf("404 err = %v, want HTTP 404", err)
		}
		if !mcpStaleSession(err) {
			t.Fatalf("404 err %v should be recognizable as a stale session", err)
		}
		if requests.Load() != 1 {
			t.Fatalf("404 requests = %d, want 1", requests.Load())
		}
	})

	t.Run("non SSE content type", func(t *testing.T) {
		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{}")
		}))
		defer srv.Close()
		err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}).
			OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(ServerNotification) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "content type") {
			t.Fatalf("content type err = %v", err)
		}
		if requests.Load() != 1 {
			t.Fatalf("content type requests = %d, want 1", requests.Load())
		}
	})

	t.Run("guards reject blocked endpoints before any request", func(t *testing.T) {
		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.Error(w, "unexpected", http.StatusBadRequest)
		}))
		defer srv.Close()
		publicOnly := true
		err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http", PublicNetworkOnly: &publicOnly}).
			OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(ServerNotification) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "SSRF guard") {
			t.Fatalf("public-only err = %v, want SSRF guard", err)
		}
		if requests.Load() != 0 {
			t.Fatalf("public-only requests = %d, want 0", requests.Load())
		}
		blocked := NewHTTPTransport(MCPServerConfig{EndpointURL: "http://169.254.169.254/mcp", Transport: "streamable-http"})
		err = blocked.OpenNotificationStream(context.Background(), "sess", "2025-11-25", func(ServerNotification) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "always blocked") {
			t.Fatalf("metadata err = %v, want always blocked", err)
		}
	})

	t.Run("retryable status then success", func(t *testing.T) {
		var gets atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if gets.Add(1) == 1 {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"recovered\"}}\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var calls atomic.Int64
		err := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}).
			OpenNotificationStream(ctx, "sess", "2025-11-25", func(note ServerNotification) error {
				calls.Add(1)
				if !strings.Contains(string(note.Params), "recovered") {
					t.Errorf("params = %s", note.Params)
				}
				cancel()
				return nil
			})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if calls.Load() != 1 || gets.Load() != 2 {
			t.Fatalf("calls=%d gets=%d, want 1/2", calls.Load(), gets.Load())
		}
	})
}
