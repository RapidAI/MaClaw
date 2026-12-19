package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type kernelMockTransport struct {
	mu            sync.Mutex
	roundTrips    []Request
	notifications []Notification
	roundTripFn   func(ctx context.Context, req Request) (Response, error)
	notifyFn      func(ctx context.Context, note Notification) error
	closed        int
}

func (m *kernelMockTransport) RoundTrip(ctx context.Context, req Request) (Response, error) {
	m.mu.Lock()
	m.roundTrips = append(m.roundTrips, req)
	fn := m.roundTripFn
	m.mu.Unlock()
	if fn == nil {
		return Response{}, fmt.Errorf("unexpected round trip %q", req.Method)
	}
	return fn(ctx, req)
}

func (m *kernelMockTransport) Notify(ctx context.Context, note Notification) error {
	m.mu.Lock()
	m.notifications = append(m.notifications, note)
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, note)
}

func (m *kernelMockTransport) Close() error {
	m.mu.Lock()
	m.closed++
	m.mu.Unlock()
	return nil
}

func (m *kernelMockTransport) countMethod(method string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, req := range m.roundTrips {
		if req.Method == method {
			n++
		}
	}
	return n
}

func (m *kernelMockTransport) countNotification(method string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, note := range m.notifications {
		if note.Method == method {
			n++
		}
	}
	return n
}

func (m *kernelMockTransport) requestsFor(method string) []Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Request
	for _, req := range m.roundTrips {
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

func kernelJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

func kernelCursor(req Request) string {
	params, _ := req.Params.(map[string]any)
	if params == nil {
		return ""
	}
	cursor, _ := params["cursor"].(string)
	return cursor
}

func TestClientConcurrentInitializeUsesSingleflight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			startOnce.Do(func() { close(started) })
			select {
			case <-release:
			case <-ctx.Done():
				return Response{}, ctx.Err()
			}
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "sess-1"}, nil
		case "tools/list":
			if req.SessionID != "sess-1" || req.ProtocolVersion != "2025-11-25" {
				return Response{}, fmt.Errorf("unexpected session/protocol %q/%q", req.SessionID, req.ProtocolVersion)
			}
			return Response{Result: kernelJSON(map[string]any{"tools": []map[string]any{{"name": "lookup"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error {
		if note.Method != "notifications/initialized" || note.SessionID != "sess-1" || note.ProtocolVersion != "2025-11-25" {
			return fmt.Errorf("unexpected notification: %+v", note)
		}
		return nil
	}
	client := NewClient(mock, ClientOptions{})
	const callers = 12
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			tools, err := client.ListTools(context.Background())
			if err == nil && (len(tools) != 1 || tools[0].Name != "lookup") {
				err = fmt.Errorf("tools = %+v", tools)
			}
			results <- err
		}()
	}
	<-started
	time.Sleep(30 * time.Millisecond)
	close(release)
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Errorf("ListTools: %v", err)
		}
	}
	if got := mock.countMethod("initialize"); got != 1 {
		t.Fatalf("initialize calls = %d, want 1", got)
	}
	if got := mock.countNotification("notifications/initialized"); got != 1 {
		t.Fatalf("initialized notifications = %d, want 1", got)
	}
	if got := mock.countMethod("tools/list"); got != callers {
		t.Fatalf("tools/list calls = %d, want %d", got, callers)
	}
}

func TestClientStatelessSessionInitializesOnceAndSlidesTTL(t *testing.T) {
	now := time.Unix(1700000000, 0)
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-06-18"})}, nil
		case "tools/list":
			if req.SessionID != "" {
				return Response{}, fmt.Errorf("stateless request carried session %q", req.SessionID)
			}
			if req.ProtocolVersion != "2025-06-18" {
				return Response{}, fmt.Errorf("protocol header %q", req.ProtocolVersion)
			}
			return Response{Result: kernelJSON(map[string]any{"tools": []any{}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error {
		if note.SessionID != "" || note.ProtocolVersion != "2025-06-18" {
			return fmt.Errorf("unexpected notification: %+v", note)
		}
		return nil
	}
	client := NewClient(mock, ClientOptions{SessionTTL: 10 * time.Second})
	client.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if _, err := client.ListTools(context.Background()); err != nil {
			t.Fatalf("ListTools before expiry: %v", err)
		}
	}
	if got := mock.countMethod("initialize"); got != 1 {
		t.Fatalf("stateless initialize calls = %d, want 1", got)
	}
	now = now.Add(6 * time.Second)
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools after 6s: %v", err)
	}
	now = now.Add(6 * time.Second)
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools after 12s (sliding): %v", err)
	}
	if got := mock.countMethod("initialize"); got != 1 {
		t.Fatalf("initialize calls after sliding refresh = %d, want 1", got)
	}
	now = now.Add(11 * time.Second)
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools after TTL expiry: %v", err)
	}
	if got := mock.countMethod("initialize"); got != 2 {
		t.Fatalf("initialize calls after expiry = %d, want 2", got)
	}
}

func TestClientStaleSession404ReplayPolicy(t *testing.T) {
	var initCount, callCount int
	validSession := ""
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			initCount++
			validSession = fmt.Sprintf("s%d", initCount)
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-06-18"}), SessionID: validSession}, nil
		case "tools/list":
			if req.SessionID != validSession {
				return Response{}, errors.New("MCP server returned HTTP 404: session expired")
			}
			return Response{Result: kernelJSON(map[string]any{"tools": []map[string]any{{"name": "lookup"}}})}, nil
		case "tools/call":
			callCount++
			params, _ := req.Params.(map[string]any)
			name, _ := params["name"].(string)
			if name == "explode" {
				return Response{}, errors.New("MCP server returned HTTP 500: boom")
			}
			if req.SessionID != validSession {
				return Response{}, errors.New("MCP server returned HTTP 404: session expired")
			}
			return Response{Result: kernelJSON(map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
	client := NewClient(mock, ClientOptions{})
	res, err := client.CallTool(context.Background(), "write", map[string]any{"v": 1}, CallOptions{})
	if err != nil || res.Text != "ok" {
		t.Fatalf("first write: res=%+v err=%v", res, err)
	}
	if initCount != 1 {
		t.Fatalf("init after first call = %d, want 1", initCount)
	}
	validSession = "s2"
	_, err = client.CallTool(context.Background(), "write", map[string]any{"v": 2}, CallOptions{})
	if err == nil || !strings.Contains(err.Error(), "outcome unknown; not retried") {
		t.Fatalf("write after 404 err = %v, want outcome unknown", err)
	}
	if callCount != 2 || initCount != 1 {
		t.Fatalf("after rejected replay callCount=%d initCount=%d, want 2/1", callCount, initCount)
	}
	res, err = client.CallTool(context.Background(), "write", map[string]any{"v": 3}, CallOptions{})
	if err != nil || res.Text != "ok" || initCount != 2 {
		t.Fatalf("write after reinit: res=%+v err=%v init=%d", res, err, initCount)
	}
	validSession = "s3"
	res, err = client.CallTool(context.Background(), "read", nil, CallOptions{Replay: ReplayReadOnly})
	if err != nil || res.Text != "ok" || initCount != 3 {
		t.Fatalf("read-only replay: res=%+v err=%v init=%d", res, err, initCount)
	}
	validSession = "s4"
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 || initCount != 4 {
		t.Fatalf("tools/list replay: tools=%+v err=%v init=%d", tools, err, initCount)
	}
	before := initCount
	_, err = client.CallTool(context.Background(), "explode", nil, CallOptions{Replay: ReplayReadOnly})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("non-404 err = %v", err)
	}
	if initCount != before {
		t.Fatalf("non-404 refreshed session: init %d -> %d", before, initCount)
	}
}

func TestClientReplay404InvalidatesRefreshedSession(t *testing.T) {
	initCount := 0
	force404 := false
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			initCount++
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: fmt.Sprintf("d%d", initCount)}, nil
		case "tools/call":
			if force404 {
				return Response{}, errors.New("MCP server returned HTTP 404: session expired")
			}
			return Response{Result: kernelJSON(map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
	client := NewClient(mock, ClientOptions{})
	if _, err := client.CallTool(context.Background(), "read", nil, CallOptions{}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	force404 = true
	if _, err := client.CallTool(context.Background(), "read", nil, CallOptions{Replay: ReplayReadOnly}); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("double 404 err = %v", err)
	}
	force404 = false
	if _, err := client.CallTool(context.Background(), "read", nil, CallOptions{}); err != nil {
		t.Fatalf("call after double 404: %v", err)
	}
	if initCount != 3 {
		t.Fatalf("initialize calls = %d, want 3 (refreshed session invalidated after replay 404)", initCount)
	}
}

func TestClientFreshSession404InvalidatesWithoutReplay(t *testing.T) {
	for _, tc := range []struct {
		name string
		opt  CallOptions
		list bool
	}{
		{name: "replay-read-only", opt: CallOptions{Replay: ReplayReadOnly}},
		{name: "replay-never", opt: CallOptions{}},
		{name: "list-tools", list: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejected := errors.New("MCP server returned HTTP 404: unknown session")
			var initCount, callCount int
			mock := &kernelMockTransport{}
			mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
				switch req.Method {
				case "initialize":
					initCount++
					return Response{
						Result:    kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}),
						SessionID: fmt.Sprintf("fresh%d", initCount),
					}, nil
				case "tools/call", "tools/list":
					callCount++
					if req.SessionID != "fresh2" {
						return Response{}, rejected
					}
					return Response{Result: kernelJSON(map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})}, nil
				default:
					return Response{}, fmt.Errorf("unexpected method %q", req.Method)
				}
			}
			mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
			client := NewClient(mock, ClientOptions{})
			call := func(v int) error {
				if tc.list {
					_, err := client.ListTools(context.Background())
					return err
				}
				res, err := client.CallTool(context.Background(), "write", map[string]any{"v": v}, tc.opt)
				if err == nil && res.Text != "ok" {
					return fmt.Errorf("result text = %q, want ok", res.Text)
				}
				return err
			}
			err := call(1)
			if !errors.Is(err, rejected) || strings.Contains(err.Error(), "outcome unknown") {
				t.Fatalf("fresh-session 404 err = %v, want the raw 404 without an outcome-unknown claim", err)
			}
			if initCount != 1 || callCount != 1 {
				t.Fatalf("after fresh-session 404 init=%d call=%d, want 1/1 (no replay)", initCount, callCount)
			}
			if sid, _ := client.SessionInfo(); sid != "" {
				t.Fatalf("session %q still cached after fresh-session 404", sid)
			}
			if err := call(2); err != nil {
				t.Fatalf("call after fresh-session 404: %v", err)
			}
			if initCount != 2 || callCount != 2 {
				t.Fatalf("after reinit init=%d call=%d, want 2/2 (next call must initialize anew)", initCount, callCount)
			}
		})
	}
}

func TestClientProtocolErrorMentioningHTTP404IsNotStale(t *testing.T) {
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		case "tools/call":
			return Response{}, &JSONRPCProtocolError{Code: -32000, Message: "HTTP 404 from upstream API"}
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
	client := NewClient(mock, ClientOptions{})
	_, err := client.CallTool(context.Background(), "search", nil, CallOptions{Replay: ReplayReadOnly})
	var toolErr *ToolCallError
	if !errors.As(err, &toolErr) || toolErr.Error() != "HTTP 404 from upstream API" {
		t.Fatalf("err = %v, want ToolCallError", err)
	}
	if got := mock.countMethod("initialize"); got != 1 {
		t.Fatalf("initialize calls = %d, want 1", got)
	}
	if got := mock.countMethod("tools/call"); got != 1 {
		t.Fatalf("tools/call calls = %d, want 1", got)
	}
}

func TestClientListToolsPaginatesDeduplicatesAndEnforcesLimits(t *testing.T) {
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		if req.Method == "initialize" {
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		}
		if req.Method != "tools/list" {
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
		switch kernelCursor(req) {
		case "":
			return Response{Result: kernelJSON(map[string]any{
				"tools": []map[string]any{
					{"name": "a", "description": "A", "annotations": map[string]any{"readOnlyHint": true}},
					{"name": "b"},
				},
				"nextCursor": "c1",
			})}, nil
		case "c1":
			return Response{Result: kernelJSON(map[string]any{
				"tools": []map[string]any{
					{"name": "b"},
					{"name": "c", "annotations": map[string]any{"readOnlyHint": false}},
				},
				"nextCursor": "c2",
			})}, nil
		case "c2":
			return Response{Result: kernelJSON(map[string]any{
				"tools": []map[string]any{{"name": "d"}},
			})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected cursor %q", kernelCursor(req))
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
	client := NewClient(mock, ClientOptions{})
	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	wantNames := []string{"a", "b", "c", "d"}
	if len(tools) != len(wantNames) {
		t.Fatalf("tools = %+v", tools)
	}
	for i, want := range wantNames {
		if tools[i].Name != want {
			t.Fatalf("tools[%d].Name = %q, want %q", i, tools[i].Name, want)
		}
	}
	if tools[0].ReadOnly == nil || !*tools[0].ReadOnly {
		t.Fatalf("tool a readOnly = %v", tools[0].ReadOnly)
	}
	if tools[2].ReadOnly == nil || *tools[2].ReadOnly {
		t.Fatalf("tool c readOnly = %v", tools[2].ReadOnly)
	}
	if tools[3].ReadOnly != nil {
		t.Fatalf("tool d readOnly = %v, want nil", tools[3].ReadOnly)
	}
	var cursors []string
	for _, req := range mock.requestsFor("tools/list") {
		cursors = append(cursors, kernelCursor(req))
	}
	if strings.Join(cursors, ",") != ",c1,c2" {
		t.Fatalf("cursors = %v", cursors)
	}

	loop := &kernelMockTransport{}
	loop.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		if req.Method == "initialize" {
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		}
		return Response{Result: kernelJSON(map[string]any{"tools": []any{}, "nextCursor": "same"})}, nil
	}
	loopClient := NewClient(loop, ClientOptions{})
	if _, err := loopClient.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "repeated cursor") {
		t.Fatalf("repeated cursor err = %v", err)
	}
	if got := loop.countMethod("tools/list"); got != 2 {
		t.Fatalf("repeated cursor tools/list calls = %d, want 2", got)
	}

	capped := &kernelMockTransport{}
	capped.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		if req.Method == "initialize" {
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		}
		cursor := kernelCursor(req)
		next := "c1"
		if cursor != "" {
			next = cursor + "x"
		}
		return Response{Result: kernelJSON(map[string]any{"tools": []any{}, "nextCursor": next})}, nil
	}
	cappedClient := NewClient(capped, ClientOptions{MaxToolPages: 2})
	if _, err := cappedClient.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "page limit") {
		t.Fatalf("page limit err = %v", err)
	}
	if got := capped.countMethod("tools/list"); got != 2 {
		t.Fatalf("page limit tools/list calls = %d, want 2", got)
	}

	bad := &kernelMockTransport{}
	bad.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		if req.Method == "initialize" {
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		}
		return Response{Result: json.RawMessage("not json")}, nil
	}
	badClient := NewClient(bad, ClientOptions{})
	if _, err := badClient.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "tools/list result") {
		t.Fatalf("malformed result err = %v", err)
	}
}

func newKernelPayloadClient(payload json.RawMessage, maxBytes int) *Client {
	mock := &kernelMockTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: "s1"}, nil
		case "tools/call":
			return Response{Result: payload}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	mock.notifyFn = func(ctx context.Context, note Notification) error { return nil }
	return NewClient(mock, ClientOptions{MaxResultBytes: maxBytes})
}

func TestClientCallToolNormalizesContentStructuredAndBinary(t *testing.T) {
	payload := kernelJSON(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": "hello"},
			{"type": "resource", "resource": map[string]any{"uri": "file:///tmp/a.txt", "text": "文件正文"}},
			{"type": "resource", "resource": map[string]any{"uri": "file:///tmp/b.bin"}},
			{"type": "image", "mimeType": "image/png", "data": "QUJDRA=="},
		},
	})
	client := newKernelPayloadClient(payload, 0)
	res, err := client.CallTool(context.Background(), "fetch", nil, CallOptions{})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	want := "hello\n文件正文\nfile:///tmp/b.bin\n[image image/png, 4 bytes]"
	if res.Text != want {
		t.Fatalf("Text = %q, want %q", res.Text, want)
	}
	if res.IsError || res.Truncated || len(res.StructuredContent) != 0 {
		t.Fatalf("unexpected flags/content: %+v", res)
	}

	structuredOnly := kernelJSON(map[string]any{
		"structuredContent": map[string]any{"items": []int{1, 2}},
	})
	res, err = newKernelPayloadClient(structuredOnly, 0).CallTool(context.Background(), "fetch", nil, CallOptions{})
	if err != nil {
		t.Fatalf("structured CallTool: %v", err)
	}
	if res.Text != "{\"items\":[1,2]}" || string(res.StructuredContent) != "{\"items\":[1,2]}" {
		t.Fatalf("structured result = %+v", res)
	}

	both := kernelJSON(map[string]any{
		"content":           []map[string]any{{"type": "text", "text": "hello"}},
		"structuredContent": map[string]any{"a": 1},
	})
	res, err = newKernelPayloadClient(both, 0).CallTool(context.Background(), "fetch", nil, CallOptions{})
	if err != nil {
		t.Fatalf("both CallTool: %v", err)
	}
	if res.Text != "hello" || string(res.StructuredContent) != "{\"a\":1}" {
		t.Fatalf("both result = %+v", res)
	}

	imageOnly := kernelJSON(map[string]any{
		"content": []map[string]any{{"type": "image", "mimeType": "image/png", "data": "QUJDRA=="}},
	})
	res, err = newKernelPayloadClient(imageOnly, 0).CallTool(context.Background(), "fetch", nil, CallOptions{})
	if err != nil || res.Text != "[image image/png, 4 bytes]" {
		t.Fatalf("image result = %+v err=%v", res, err)
	}

	isErr := kernelJSON(map[string]any{
		"isError": true,
		"content": []map[string]any{{"type": "text", "text": "quota exceeded"}},
	})
	res, err = newKernelPayloadClient(isErr, 0).CallTool(context.Background(), "fetch", nil, CallOptions{})
	var toolErr *ToolCallError
	if !errors.As(err, &toolErr) || toolErr.Error() != "quota exceeded" {
		t.Fatalf("isError err = %v", err)
	}
	if !res.IsError || res.Text != "quota exceeded" {
		t.Fatalf("isError result = %+v", res)
	}
}

func TestClientCallToolTruncatesLongTextWithExplicitMarker(t *testing.T) {
	long := strings.Repeat("汉", 100)
	payload := kernelJSON(map[string]any{
		"content": []map[string]any{{"type": "text", "text": long}},
	})
	client := newKernelPayloadClient(payload, 64)
	res, err := client.CallTool(context.Background(), "big", nil, CallOptions{})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if !utf8.ValidString(res.Text) {
		t.Fatalf("truncated text is not valid UTF-8: %q", res.Text)
	}
	if !strings.Contains(res.Text, "[truncated: MCP result exceeded 64 bytes]") {
		t.Fatalf("missing truncation marker: %q", res.Text)
	}
	if strings.Contains(res.Text, long) {
		t.Fatal("full long text survived truncation")
	}
	prefix := strings.SplitN(res.Text, "\n", 2)[0]
	if len(prefix) > 64 || strings.TrimSpace(prefix) == "" {
		t.Fatalf("truncated prefix len = %d", len(prefix))
	}

	largeStructured := kernelJSON(map[string]any{
		"structuredContent": map[string]any{"blob": strings.Repeat("x", 100)},
	})
	res, err = newKernelPayloadClient(largeStructured, 32).CallTool(context.Background(), "big", nil, CallOptions{})
	if err != nil {
		t.Fatalf("structured truncation CallTool: %v", err)
	}
	if !res.Truncated || len(res.StructuredContent) != 0 {
		t.Fatalf("structured truncation = %+v", res)
	}
	if !strings.Contains(res.Text, "[truncated: MCP result exceeded 32 bytes]") {
		t.Fatalf("structured text missing marker: %q", res.Text)
	}
}

func TestClientDialHTTPStatelessSessionAndJSONRPCError(t *testing.T) {
	var initCount, noticeCount, listCount atomic.Int32
	var sawProtocol atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch body.Method {
		case "initialize":
			initCount.Add(1)
			_, _ = w.Write(kernelJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      body.ID,
				"result":  map[string]any{"protocolVersion": "2025-11-25"},
			}))
		case "notifications/initialized":
			noticeCount.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			listCount.Add(1)
			sawProtocol.Store(r.Header.Get("MCP-Protocol-Version"))
			_, _ = w.Write(kernelJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      body.ID,
				"result":  map[string]any{"tools": []map[string]any{{"name": "lookup"}}},
			}))
		case "tools/call":
			var params struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(body.Params, &params)
			if params.Name == "fail" {
				_, _ = w.Write(kernelJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      body.ID,
					"error":   map[string]any{"code": -32602, "message": "date is required"},
				}))
				return
			}
			_, _ = w.Write(kernelJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      body.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
			}))
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := Dial(context.Background(), ServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if client.ID() != srv.URL {
		t.Fatalf("ID = %q, want %q", client.ID(), srv.URL)
	}
	for i := 0; i < 2; i++ {
		tools, err := client.ListTools(context.Background())
		if err != nil || len(tools) != 1 || tools[0].Name != "lookup" {
			t.Fatalf("ListTools[%d] = %+v err=%v", i, tools, err)
		}
	}
	res, err := client.CallTool(context.Background(), "echo", map[string]any{"x": 1}, CallOptions{})
	if err != nil || res.Text != "ok" {
		t.Fatalf("CallTool = %+v err=%v", res, err)
	}
	_, err = client.CallTool(context.Background(), "fail", nil, CallOptions{Replay: ReplayReadOnly})
	var toolErr *ToolCallError
	if !errors.As(err, &toolErr) || toolErr.Error() != "date is required" {
		t.Fatalf("JSON-RPC error = %v, want ToolCallError", err)
	}
	if got := initCount.Load(); got != 1 {
		t.Fatalf("initialize calls = %d, want 1 (stateless session must be cached)", got)
	}
	if got := noticeCount.Load(); got != 1 {
		t.Fatalf("initialized notifications = %d, want 1", got)
	}
	if got := listCount.Load(); got != 2 {
		t.Fatalf("tools/list calls = %d, want 2", got)
	}
	if got, _ := sawProtocol.Load().(string); got != "2025-11-25" {
		t.Fatalf("MCP-Protocol-Version = %q, want 2025-11-25", got)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := client.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("ListTools after Close err = %v", err)
	}

	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	_, err = tr.RoundTrip(context.Background(), Request{
		Method: "tools/call",
		Params: map[string]any{"name": "fail", "arguments": map[string]any{}},
	})
	if err == nil || err.Error() != "MCP JSON-RPC error (code -32602): date is required" {
		t.Fatalf("transport error = %v", err)
	}
	var protocol *JSONRPCProtocolError
	if !errors.As(err, &protocol) || protocol.Code != -32602 || protocol.Message != "date is required" {
		t.Fatalf("errors.As JSONRPCProtocolError = %v", protocol)
	}
	if _, ok := JSONRPCToolCallError(err); !ok {
		t.Fatalf("JSONRPCToolCallError(%v) = false", err)
	}
}

func TestClientDialErrorsAndUnknownProtocolVersion(t *testing.T) {
	if _, err := Dial(context.Background(), ServerConfig{}); err == nil {
		t.Fatal("Dial empty config should fail")
	}
	if _, err := Dial(context.Background(), ServerConfig{Command: "echo", EndpointURL: "http://127.0.0.1:1"}); err == nil || !strings.Contains(err.Error(), "both command and endpoint") {
		t.Fatalf("ambiguous config err = %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(kernelJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      body.ID,
			"result":  map[string]any{"protocolVersion": "2099-01-01"},
		}))
	}))
	defer srv.Close()
	_, err := Dial(context.Background(), ServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	if err == nil || !strings.Contains(err.Error(), "unsupported protocol version") {
		t.Fatalf("unknown version err = %v", err)
	}
}

func TestClientDialStdioListAndCallTool(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	client, err := Dial(context.Background(), ServerConfig{
		ID:         "stdio-kernel",
		Transport:  "stdio",
		Command:    cfg.Command,
		Args:       cfg.Args,
		Env:        cfg.Env,
		WorkingDir: cfg.WorkingDir,
	})
	if err != nil {
		t.Fatalf("Dial stdio: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if client.ID() != "stdio-kernel" {
		t.Fatalf("ID = %q", client.ID())
	}
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("ListTools = %+v err=%v", tools, err)
	}
	res, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "hello"}, CallOptions{})
	if err != nil || res.Text != "hello" {
		t.Fatalf("CallTool = %+v err=%v", res, err)
	}
	_, err = client.CallTool(context.Background(), "missing-tool", nil, CallOptions{Replay: ReplayReadOnly})
	var stdioToolErr *ToolCallError
	if !errors.As(err, &stdioToolErr) || stdioToolErr.Error() != "unknown tool: missing-tool" {
		t.Fatalf("stdio JSON-RPC error = %v, want ToolCallError", err)
	}
	sid, protocol := client.SessionInfo()
	if sid != "" || protocol != "2024-11-05" {
		t.Fatalf("session info = %q/%q, want empty/2024-11-05", sid, protocol)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := client.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("ListTools after Close err = %v", err)
	}
}

type kernelStreamingTransport struct {
	kernelMockTransport
	mu        sync.Mutex
	sessions  []string
	protocols []string
	calls     int
	streamFn  func(ctx context.Context, sessionID, protocol string, on func(ServerNotification) error) error
}

func (m *kernelStreamingTransport) OpenNotificationStream(ctx context.Context, sessionID, protocolVersion string, on func(ServerNotification) error) error {
	m.mu.Lock()
	m.sessions = append(m.sessions, sessionID)
	m.protocols = append(m.protocols, protocolVersion)
	m.calls++
	fn := m.streamFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID, protocolVersion, on)
	}
	return nil
}

func TestClientTerminateSessionDeletesAndClearsSession(t *testing.T) {
	var deletes atomic.Int64
	captures := make(chan [3]string, 4)
	var initCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			captures <- [3]string{r.Header.Get("Mcp-Session-Id"), r.Header.Get("MCP-Protocol-Version"), r.Header.Get("Authorization")}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch body.Method {
		case "initialize":
			n := initCount.Add(1)
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("sess-%d", n))
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"tools": []map[string]any{{"name": "lookup"}}}}))
		default:
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := Dial(context.Background(), ServerConfig{
		EndpointURL: srv.URL,
		Transport:   "streamable-http",
		APIKey:      "key-1",
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if sid, proto := client.SessionInfo(); sid != "sess-1" || proto != "2025-11-25" {
		t.Fatalf("session = %q/%q, want sess-1/2025-11-25", sid, proto)
	}
	if err := client.TerminateSession(context.Background()); err != nil {
		t.Fatalf("TerminateSession: %v", err)
	}
	cap := <-captures
	if cap[0] != "sess-1" || cap[1] != "2025-11-25" || cap[2] != "Bearer key-1" {
		t.Fatalf("DELETE capture = %v", cap)
	}
	if sid, proto := client.SessionInfo(); sid != "" || proto != "" {
		t.Fatalf("session after terminate = %q/%q, want cleared", sid, proto)
	}
	if err := client.TerminateSession(context.Background()); err != nil {
		t.Fatalf("second TerminateSession: %v", err)
	}
	if deletes.Load() != 1 {
		t.Fatalf("deletes = %d, want 1 (no DELETE without a session)", deletes.Load())
	}
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools after terminate: %v", err)
	}
	if sid, _ := client.SessionInfo(); sid != "sess-2" {
		t.Fatalf("session after reinit = %q, want sess-2", sid)
	}
	if initCount.Load() != 2 {
		t.Fatalf("initialize count = %d, want 2", initCount.Load())
	}
}

func TestClientTerminateSessionUnsupportedAndNoSession(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected", http.StatusBadRequest)
	}))
	defer srv.Close()
	httpClient := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	if err := httpClient.TerminateSession(context.Background()); err != nil {
		t.Fatalf("uninitialized TerminateSession: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("uninitialized TerminateSession sent %d request(s)", requests.Load())
	}
	plain := NewClient(&kernelMockTransport{}, ClientOptions{})
	if err := plain.TerminateSession(context.Background()); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("unsupported transport err = %v, want ErrNotImplemented", err)
	}
	var nilClient *Client
	if err := nilClient.TerminateSession(context.Background()); err == nil {
		t.Fatal("nil client should fail")
	}
}

func TestClientOpenNotificationStreamUsesSessionAndInvalidatesRejectedSession(t *testing.T) {
	var initCount atomic.Int64
	mock := &kernelStreamingTransport{}
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			n := initCount.Add(1)
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"}), SessionID: fmt.Sprintf("sess-%d", n)}, nil
		case "tools/list":
			return Response{Result: kernelJSON(map[string]any{"tools": []map[string]any{{"name": "lookup"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	var seen []ServerNotification
	var reject atomic.Bool
	mock.streamFn = func(ctx context.Context, sessionID, protocol string, on func(ServerNotification) error) error {
		if reject.Load() {
			return fmt.Errorf("MCP server returned HTTP 404 for GET notification stream")
		}
		if sessionID != "sess-1" || protocol != "2025-11-25" {
			return fmt.Errorf("stream session/protocol = %q/%q, want sess-1/2025-11-25", sessionID, protocol)
		}
		return on(ServerNotification{Method: "notifications/message", Params: kernelJSON(map[string]any{"data": "hi"})})
	}
	client := NewClient(mock, ClientOptions{})
	if err := client.OpenNotificationStream(context.Background(), func(note ServerNotification) error {
		seen = append(seen, note)
		return nil
	}); err != nil {
		t.Fatalf("OpenNotificationStream: %v", err)
	}
	if len(seen) != 1 || seen[0].Method != "notifications/message" || !strings.Contains(string(seen[0].Params), "hi") {
		t.Fatalf("seen = %+v", seen)
	}
	if initCount.Load() != 1 {
		t.Fatalf("initialize count = %d, want 1", initCount.Load())
	}
	if sid, proto := client.SessionInfo(); sid != "sess-1" || proto != "2025-11-25" {
		t.Fatalf("session = %q/%q, want sess-1/2025-11-25", sid, proto)
	}
	userErr := errors.New("user callback failed while reporting HTTP 404")
	if err := client.OpenNotificationStream(context.Background(), func(ServerNotification) error { return userErr }); !errors.Is(err, userErr) {
		t.Fatalf("callback error = %v, want user error", err)
	}
	if sid, proto := client.SessionInfo(); sid != "sess-1" || proto != "2025-11-25" {
		t.Fatalf("callback error mentioning HTTP 404 invalidated session: %q/%q", sid, proto)
	}
	reject.Store(true)
	err := client.OpenNotificationStream(context.Background(), func(ServerNotification) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("rejected stream err = %v", err)
	}
	if sid, proto := client.SessionInfo(); sid != "" || proto != "" {
		t.Fatalf("session after rejected stream = %q/%q, want invalidated", sid, proto)
	}
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools after invalidation: %v", err)
	}
	if initCount.Load() != 2 {
		t.Fatalf("initialize count after invalidation = %d, want 2", initCount.Load())
	}
	plain := NewClient(&kernelMockTransport{}, ClientOptions{})
	if err := plain.OpenNotificationStream(context.Background(), func(ServerNotification) error { return nil }); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("unsupported stream err = %v, want ErrNotImplemented", err)
	}
}
