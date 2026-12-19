package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func TestProgressTokenKeyAndParseProgressNotification(t *testing.T) {
	strKey, ok := progressTokenKey(json.RawMessage(`"abc"`))
	if !ok || strKey != "s:abc" {
		t.Fatalf("string token key = %q/%v", strKey, ok)
	}
	n1, ok := progressTokenKey(json.RawMessage(`1`))
	n2, ok2 := progressTokenKey(json.RawMessage(`1.0`))
	if !ok || !ok2 || n1 != n2 {
		t.Fatalf("numeric token keys = %q/%v and %q/%v, want equal", n1, ok, n2, ok2)
	}
	nStr, ok := progressTokenKey(json.RawMessage(`"1"`))
	if !ok || nStr == n1 {
		t.Fatalf("string token %q must differ from numeric %q", nStr, n1)
	}
	// Decimal-exact canonicalization: large adjacent integers must not alias,
	// equivalent spellings must collapse, and huge exponents stay valid.
	big1, ok1 := progressTokenKey(json.RawMessage(`9007199254740992`))
	big2, ok2 := progressTokenKey(json.RawMessage(`9007199254740993`))
	if !ok1 || !ok2 || big1 == big2 {
		t.Fatalf("large numeric tokens aliased: %q/%v vs %q/%v", big1, ok1, big2, ok2)
	}
	for _, group := range [][]string{{"1", "1.0", "1e0", "10e-1"}, {"100", "1e2", "1.00e2"}, {"-0", "0", "0.0e5"}} {
		first, firstOK := progressTokenKey(json.RawMessage(group[0]))
		for _, variant := range group[1:] {
			got, gotOK := progressTokenKey(json.RawMessage(variant))
			if !firstOK || !gotOK || got != first {
				t.Fatalf("numeric token %q = %q/%v, want %q", variant, got, gotOK, first)
			}
		}
	}
	hugeA, hugeAOK := progressTokenKey(json.RawMessage(`1e999999999999999999999`))
	hugeB, hugeBOK := progressTokenKey(json.RawMessage(`10e999999999999999999998`))
	if !hugeAOK || !hugeBOK || hugeA != hugeB {
		t.Fatalf("huge exponent canonicalization = %q/%v vs %q/%v", hugeA, hugeAOK, hugeB, hugeBOK)
	}
	maxExp := "1e" + strings.Repeat("9", mcpMaxProgressTokenExponentDigits)
	if key, ok := progressTokenKey(json.RawMessage(maxExp)); !ok || key == "" {
		t.Fatalf("exponent at digit limit was rejected: %q/%v", key, ok)
	}
	overExp := "1e" + strings.Repeat("9", mcpMaxProgressTokenExponentDigits+1)
	if _, ok := progressTokenKey(json.RawMessage(overExp)); ok {
		t.Fatal("oversized exponent literal was accepted")
	}
	for _, bad := range []string{"", "null", "true", "{}", "[]", "\"unterminated"} {
		if _, ok := progressTokenKey(json.RawMessage(bad)); ok {
			t.Fatalf("progressTokenKey(%q) accepted an invalid token", bad)
		}
	}

	params := json.RawMessage(`{"progressToken":"tok-1","progress":0.5,"total":2,"message":"half"}`)
	note, ok := parseProgressNotification(params)
	if !ok || note.Progress != 0.5 || note.Total == nil || *note.Total != 2 || note.Message != "half" {
		t.Fatalf("parseProgressNotification = %+v/%v", note, ok)
	}
	var token string
	if err := json.Unmarshal(note.ProgressToken, &token); err != nil || token != "tok-1" {
		t.Fatalf("parsed token = %q/%v", token, err)
	}
	for _, bad := range []string{
		"",
		"null",
		`{"progressToken":"t"}`,
		`{"progressToken":"t","progress":"50"}`,
		`{"progressToken":null,"progress":1}`,
		`{"progressToken":{},"progress":1}`,
	} {
		if _, ok := parseProgressNotification(json.RawMessage(bad)); ok {
			t.Fatalf("parseProgressNotification(%q) accepted malformed params", bad)
		}
	}
	if !progressNotificationMatches(ProgressNotification{ProgressToken: json.RawMessage(`1`)}, json.RawMessage(`1.0`)) {
		t.Fatal("numeric tokens 1 and 1.0 should match")
	}
	if progressNotificationMatches(ProgressNotification{ProgressToken: json.RawMessage(`"1"`)}, json.RawMessage(`1`)) {
		t.Fatal("string token and numeric token must not match")
	}
	if _, ok := ProgressFromServerNotification(ServerNotification{Method: "notifications/message", Params: params}); ok {
		t.Fatal("non-progress notification decoded as progress")
	}
	if got, ok := ProgressFromServerNotification(ServerNotification{Method: "notifications/progress", Params: params}); !ok || got.Progress != 0.5 {
		t.Fatalf("ProgressFromServerNotification = %+v/%v", got, ok)
	}
}

func TestClientCallToolInjectsProgressTokenAndFiltersCallback(t *testing.T) {
	mock := &kernelMockTransport{}
	var calls int
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"})}, nil
		case "tools/call":
			calls++
			params, _ := req.Params.(map[string]any)
			meta, hasMeta := params["_meta"].(map[string]any)
			if calls == 1 {
				rawToken, ok := meta["progressToken"].(string)
				if !hasMeta || !ok || rawToken == "" {
					return Response{}, errors.New("tools/call missing params._meta.progressToken")
				}
				expected, _ := json.Marshal(rawToken)
				if !progressNotificationMatches(ProgressNotification{ProgressToken: req.ProgressToken}, expected) {
					return Response{}, fmt.Errorf("request progress token = %s, want %s", req.ProgressToken, expected)
				}
				if req.OnProgress == nil {
					return Response{}, errors.New("tools/call OnProgress is nil")
				}
				req.OnProgress(ProgressNotification{ProgressToken: json.RawMessage(`"wrong"`), Progress: 99})
				total := 2.0
				req.OnProgress(ProgressNotification{ProgressToken: req.ProgressToken, Progress: 1, Total: &total, Message: "half"})
			} else if hasMeta || req.OnProgress != nil || len(req.ProgressToken) != 0 {
				return Response{}, errors.New("CallOptions without OnProgress must not advertise a token")
			}
			return Response{Result: kernelJSON(map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	client := NewClient(mock, ClientOptions{})
	var got []ProgressNotification
	res, err := client.CallTool(context.Background(), "work", nil, CallOptions{
		OnProgress: func(note ProgressNotification) { got = append(got, note) },
	})
	if err != nil {
		t.Fatalf("CallTool with progress: %v", err)
	}
	if res.Text != "ok" {
		t.Fatalf("result text = %q", res.Text)
	}
	if len(got) != 1 || got[0].Progress != 1 || got[0].Total == nil || *got[0].Total != 2 || got[0].Message != "half" {
		t.Fatalf("progress callbacks = %+v", got)
	}
	if _, err := client.CallTool(context.Background(), "work", nil, CallOptions{}); err != nil {
		t.Fatalf("CallTool without progress: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("progress callbacks after plain call = %d, want 1", len(got))
	}
}

func TestClientCallToolReceivesStdioProgress(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	client := NewClient(tr, ClientOptions{})
	var mu sync.Mutex
	var got []ProgressNotification
	res, err := client.CallTool(context.Background(), "progress", map[string]any{
		"count":      3,
		"distractor": true,
	}, CallOptions{
		OnProgress: func(note ProgressNotification) {
			mu.Lock()
			got = append(got, note)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("CallTool(progress): %v", err)
	}
	if res.Text != "progress-done" {
		t.Fatalf("result text = %q", res.Text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("progress callbacks = %+v, want 3", got)
	}
	var firstToken string
	if err := json.Unmarshal(got[0].ProgressToken, &firstToken); err != nil {
		t.Fatalf("progress token: %v", err)
	}
	if !strings.HasPrefix(firstToken, "mcp-progress-") {
		t.Fatalf("progress token = %q", firstToken)
	}
	for i, note := range got {
		if note.Progress != float64(i+1) || note.Total == nil || *note.Total != 3 || note.Message != fmt.Sprintf("step %d", i+1) {
			t.Fatalf("progress[%d] = %+v", i, note)
		}
		var token string
		if err := json.Unmarshal(note.ProgressToken, &token); err != nil || token != firstToken {
			t.Fatalf("progress[%d] token = %q/%v, want %q", i, token, err, firstToken)
		}
	}
}
func TestStdioTransportRoutesProgressByRequestToken(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	var got []ProgressNotification
	_, err := tr.RoundTrip(context.Background(), Request{
		Method: "tools/call",
		Params: map[string]any{
			"name":      "progress",
			"arguments": map[string]any{"count": 2, "distractor": true},
			"_meta":     map[string]any{"progressToken": "direct-token"},
		},
		ProgressToken: json.RawMessage(`"direct-token"`),
		OnProgress: func(note ProgressNotification) {
			got = append(got, note)
		},
	})
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if len(got) != 2 || got[0].Progress != 1 || got[1].Progress != 2 {
		t.Fatalf("progress callbacks = %+v, want 2 matching notifications", got)
	}
}

func waitForStdioStderr(t *testing.T, tr *StdioTransport, substr string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		tail := tr.StderrTail()
		if strings.Contains(tail, substr) {
			return tail
		}
		if time.Now().After(deadline) {
			t.Fatalf("stderr tail did not contain %q: %q", substr, tail)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStdioTransportSendsCancelNotificationOnTimeout(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	started := time.Now()
	_, err := tr.RoundTrip(context.Background(), Request{
		Method:  "tools/call",
		Params:  map[string]any{"name": "hang", "arguments": map[string]any{"sleep_ms": 60000}},
		Timeout: 150 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "timeout waiting for response") {
		t.Fatalf("RoundTrip error = %v, want response timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("timeout request took %s", elapsed)
	}
	tail := waitForStdioStderr(t, tr, "CANCEL_NOTICE")
	if !regexp.MustCompile(`CANCEL_NOTICE \d+ timeout`).MatchString(tail) {
		t.Fatalf("stderr tail = %q, want CANCEL_NOTICE <id> timeout", tail)
	}
}

func TestClientCallToolDeadlineSendsStdioCancel(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	client := NewClient(tr, ClientOptions{})
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := client.CallTool(ctx, "hang", map[string]any{"sleep_ms": 60000}, CallOptions{})
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CallTool error = %v, want deadline exceeded", err)
	}
	tail := waitForStdioStderr(t, tr, "CANCEL_NOTICE")
	if !strings.Contains(tail, "context deadline exceeded") {
		t.Fatalf("stderr tail = %q, want cancel reason", tail)
	}
}

func TestHTTPTransportStreamsProgressBeforeReply(t *testing.T) {
	progressSeen := make(chan struct{})
	var seenOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Meta struct {
					ProgressToken json.RawMessage `json:"progressToken"`
				} `json:"_meta"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-1")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			token := strings.TrimSpace(string(body.Params.Meta.ProgressToken))
			if token == "" || token == "null" {
				http.Error(w, "missing progress token", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":%s,\"progress\":1,\"total\":2,\"message\":\"half\"}}\n\n", token)
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-progressSeen:
			case <-r.Context().Done():
				return
			}
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"streamed\"}]}}\n\n", body.ID)
			if flusher != nil {
				flusher.Flush()
			}
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got []ProgressNotification
	res, err := client.CallTool(ctx, "stream", nil, CallOptions{
		OnProgress: func(note ProgressNotification) {
			got = append(got, note)
			seenOnce.Do(func() { close(progressSeen) })
		},
	})
	if err != nil {
		t.Fatalf("CallTool(stream): %v", err)
	}
	if res.Text != "streamed" {
		t.Fatalf("result text = %q", res.Text)
	}
	if len(got) != 1 || got[0].Progress != 1 || got[0].Total == nil || *got[0].Total != 2 || got[0].Message != "half" {
		t.Fatalf("progress callbacks = %+v", got)
	}
}

func TestHTTPTransportCallToolProgressWithJSONResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Meta struct {
					ProgressToken json.RawMessage `json:"progressToken"`
				} `json:"_meta"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			if strings.TrimSpace(string(body.Params.Meta.ProgressToken)) == "" {
				http.Error(w, "missing progress token", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "plain"}}}}))
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	var got []ProgressNotification
	res, err := client.CallTool(context.Background(), "plain", nil, CallOptions{
		OnProgress: func(note ProgressNotification) { got = append(got, note) },
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.Text != "plain" || len(got) != 0 {
		t.Fatalf("result = %q, progress = %+v", res.Text, got)
	}
}

type httpCancelledNotice struct {
	requestID string
	reason    string
	sessionID string
	protocol  string
}

func TestHTTPTransportSendsCancelOnContextCancellation(t *testing.T) {
	callStarted := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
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
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-9")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"tools": []map[string]any{{"name": "block"}}}}))
		case "tools/call":
			select {
			case callStarted <- strings.TrimSpace(string(body.ID)):
			default:
			}
			<-r.Context().Done()
		case "notifications/cancelled":
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
				sessionID: r.Header.Get("Mcp-Session-Id"),
				protocol:  r.Header.Get("MCP-Protocol-Version"),
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := client.CallTool(ctx, "block", nil, CallOptions{})
		errCh <- err
	}()
	var callID string
	select {
	case callID = <-callStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive tools/call")
	}
	cancel()
	select {
	case err := <-errCh:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("CallTool error = %v, want context canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallTool did not return after cancellation")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled")
	}
	if got.requestID != callID {
		t.Fatalf("cancel requestId = %q, want %q", got.requestID, callID)
	}
	if !strings.Contains(got.reason, "context canceled") {
		t.Fatalf("cancel reason = %q", got.reason)
	}
	if got.sessionID != "sess-9" || got.protocol != "2025-11-25" {
		t.Fatalf("cancel headers = session %q protocol %q", got.sessionID, got.protocol)
	}
}

func TestReadMCPSSEStreamPayloadDeliversProgressAndReturnsReply(t *testing.T) {
	stream := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"tok\",\"progress\":1}}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"other\",\"progress\":2}}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"ok\":true}}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{}}\n\n"
	var got []ProgressNotification
	payload, err := readMCPSSEStreamPayload(strings.NewReader(stream), 7, json.RawMessage(`"tok"`), func(note ProgressNotification) {
		got = append(got, note)
	})
	if err != nil {
		t.Fatalf("readMCPSSEStreamPayload: %v", err)
	}
	if len(got) != 1 || got[0].Progress != 1 {
		t.Fatalf("progress callbacks = %+v", got)
	}
	if !strings.Contains(string(payload), `"id":7`) {
		t.Fatalf("payload = %s, want reply id 7", payload)
	}
}

func TestReadMCPSSEStreamPayloadErrors(t *testing.T) {
	progressOnly := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"tok\",\"progress\":1}}\n\n"
	wrongID := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{}}\n\n"
	cases := []struct {
		name    string
		body    io.Reader
		wantErr string
	}{
		{name: "empty stream", body: strings.NewReader(""), wantErr: "no data field found in SSE stream"},
		{name: "progress without reply", body: strings.NewReader(progressOnly), wantErr: "MCP JSON-RPC response for id 7 not found in SSE stream"},
		{name: "wrong id", body: strings.NewReader(wrongID), wantErr: "id mismatch: got 8, want 7"},
		{name: "read error", body: iotest.ErrReader(errors.New("boom")), wantErr: "failed to read MCP response body: boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readMCPSSEStreamPayload(tc.body, 7, json.RawMessage(`"tok"`), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestMCPResponseLimitReaderBoundsTotalBytes(t *testing.T) {
	ok := newMCPResponseLimitReader(strings.NewReader("12345"), 5)
	data, err := io.ReadAll(ok)
	if err != nil || string(data) != "12345" {
		t.Fatalf("exact limit read = %q/%v", data, err)
	}
	over := newMCPResponseLimitReader(strings.NewReader("123456"), 5)
	if _, err := io.ReadAll(over); err == nil || !strings.Contains(err.Error(), "exceeded 5 bytes") {
		t.Fatalf("over limit error = %v", err)
	}
}

type progressTestTimeoutError struct{}

func (progressTestTimeoutError) Error() string   { return "i/o timeout" }
func (progressTestTimeoutError) Timeout() bool   { return true }
func (progressTestTimeoutError) Temporary() bool { return true }

func TestMCPAbandonedRequestReason(t *testing.T) {
	if reason, ok := mcpAbandonedRequestReason(context.Background(), nil); ok || reason != "" {
		t.Fatalf("no cause = %q/%v, want not abandoned", reason, ok)
	}
	if reason, ok := mcpAbandonedRequestReason(context.Background(), context.DeadlineExceeded); !ok || reason != "timeout" {
		t.Fatalf("deadline cause = %q/%v, want timeout", reason, ok)
	}
	if reason, ok := mcpAbandonedRequestReason(context.Background(), fmt.Errorf("wrap: %w", context.Canceled)); !ok || reason != "context canceled" {
		t.Fatalf("canceled cause = %q/%v, want context canceled", reason, ok)
	}
	if reason, ok := mcpAbandonedRequestReason(context.Background(), progressTestTimeoutError{}); !ok || reason != "timeout" {
		t.Fatalf("net timeout cause = %q/%v, want timeout", reason, ok)
	}
	if reason, ok := mcpAbandonedRequestReason(context.Background(), errors.New("protocol rejected")); ok || reason != "" {
		t.Fatalf("protocol error = %q/%v, want not abandoned", reason, ok)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if reason, ok := mcpAbandonedRequestReason(ctx, nil); !ok || reason != "context canceled" {
		t.Fatalf("canceled context = %q/%v, want context canceled", reason, ok)
	}
}

func TestMaybeSendMCPCancellationHandlesTransportTimeoutAndGuards(t *testing.T) {
	captured := make(chan httpCancelledNotice, 4)
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if body.Method != mcpCancelledMethod {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason"`
		}
		_ = json.Unmarshal(body.Params, &params)
		select {
		case captured <- httpCancelledNotice{
			requestID: strings.TrimSpace(string(params.RequestID)),
			reason:    params.Reason,
			sessionID: r.Header.Get("Mcp-Session-Id"),
			protocol:  r.Header.Get("MCP-Protocol-Version"),
		}:
		default:
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	config := MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}
	maybeSendMCPCancellation(context.Background(), progressTestTimeoutError{}, config, "tools/call", 42, "sess-7", "2025-11-25")
	select {
	case got := <-captured:
		if got.requestID != "42" || got.reason != "timeout" || got.sessionID != "sess-7" || got.protocol != "2025-11-25" {
			t.Fatalf("cancel capture = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive notifications/cancelled for a transport timeout")
	}
	before := requests.Load()
	maybeSendMCPCancellation(context.Background(), progressTestTimeoutError{}, config, "initialize", 43, "sess-7", "2025-11-25")
	maybeSendMCPCancellation(context.Background(), errors.New("protocol rejected"), config, "tools/call", 44, "sess-7", "2025-11-25")
	time.Sleep(120 * time.Millisecond)
	if after := requests.Load(); after != before {
		t.Fatalf("guarded cancellations sent %d extra request(s)", after-before)
	}
}

func TestHTTPTransportPreCanceledContextDoesNotSendCancel(t *testing.T) {
	var cancels atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"tools": []map[string]any{{"name": "work"}}}}))
		case mcpCancelledMethod:
			cancels.Add(1)
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.CallTool(ctx, "work", nil, CallOptions{}); err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("CallTool error = %v, want context canceled", err)
	}
	time.Sleep(150 * time.Millisecond)
	if n := cancels.Load(); n != 0 {
		t.Fatalf("cancel notifications = %d, want 0 for a pre-canceled context", n)
	}
}

func TestHTTPTransportCancelSkipsInitialize(t *testing.T) {
	initStarted := make(chan struct{}, 1)
	stop := make(chan struct{})
	var cancels atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if body.Method == mcpCancelledMethod {
			cancels.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if body.Method == "initialize" {
			select {
			case initStarted <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
			return
		}
		http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
	}))
	defer srv.Close()
	defer close(stop)
	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := client.CallTool(ctx, "work", nil, CallOptions{})
		errCh <- err
	}()
	select {
	case <-initStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive initialize")
	}
	cancel()
	select {
	case err := <-errCh:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("CallTool error = %v, want context canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallTool did not return after cancellation")
	}
	time.Sleep(150 * time.Millisecond)
	if n := cancels.Load(); n != 0 {
		t.Fatalf("cancel notifications = %d, want 0 for initialize", n)
	}
}

func TestHTTPTransportSendsCancelOnStreamCancellation(t *testing.T) {
	callID := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
	stop := make(chan struct{})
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
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			select {
			case callID <- strings.TrimSpace(string(body.ID)):
			default:
			}
			var params struct {
				Meta struct {
					ProgressToken json.RawMessage `json:"progressToken"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(body.Params, &params)
			token := strings.TrimSpace(string(params.Meta.ProgressToken))
			if token == "" || token == "null" {
				http.Error(w, "missing progress token", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":%s,\"progress\":1}}\n\n", token)
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		case mcpCancelledMethod:
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	defer close(stop)
	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	errCh := make(chan error, 1)
	go func() {
		_, err := client.CallTool(ctx, "stream", nil, CallOptions{
			OnProgress: func(note ProgressNotification) {
				once.Do(func() {
					cancel()
				})
			},
		})
		errCh <- err
	}()
	select {
	case err := <-errCh:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("CallTool error = %v, want context canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CallTool did not return after progress callback canceled the stream")
	}
	var id string
	select {
	case id = <-callID:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not record tools/call id")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled after stream cancellation")
	}
	if got.requestID != id || !strings.Contains(got.reason, "context canceled") {
		t.Fatalf("cancel capture = %+v, want requestId %q and context canceled", got, id)
	}
}

func TestReadMCPSSEStreamPayloadSkipsMismatchedReplyUntilMatch(t *testing.T) {
	stream := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{}}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"tok\",\"progress\":2}}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"ok\":true}}\n\n"
	var got []ProgressNotification
	payload, err := readMCPSSEStreamPayload(strings.NewReader(stream), 7, json.RawMessage(`"tok"`), func(note ProgressNotification) {
		got = append(got, note)
	})
	if err != nil {
		t.Fatalf("readMCPSSEStreamPayload: %v", err)
	}
	if !strings.Contains(string(payload), `"id":7`) {
		t.Fatalf("payload = %s, want reply id 7", payload)
	}
	if len(got) != 1 || got[0].Progress != 2 {
		t.Fatalf("progress callbacks = %+v", got)
	}
}

func TestStdioTransportDoesNotCancelInitialize(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, map[string]string{stdioHelperSlowInitialize: "1"}))
	_, err := tr.RoundTrip(context.Background(), Request{
		Method:  "initialize",
		Params:  map[string]any{},
		Timeout: 150 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "timeout waiting for response") {
		t.Fatalf("initialize RoundTrip error = %v, want timeout", err)
	}
	time.Sleep(250 * time.Millisecond)
	if tail := tr.StderrTail(); strings.Contains(tail, "CANCEL_NOTICE") {
		t.Fatalf("initialize timeout sent cancellation: %q", tail)
	}
}

func TestStdioTransportSendsCancelOnContextCancel(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := tr.RoundTrip(ctx, Request{
			Method: "tools/call",
			Params: map[string]any{"name": "hang", "arguments": map[string]any{"sleep_ms": 60000}},
		})
		errCh <- err
	}()
	waitForStdioStderr(t, tr, "HANG_STARTED")
	cancel()
	select {
	case err := <-errCh:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("RoundTrip error = %v, want context canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RoundTrip did not return after context cancellation")
	}
	tail := waitForStdioStderr(t, tr, "CANCEL_NOTICE")
	if !strings.Contains(tail, "context canceled") {
		t.Fatalf("stderr tail = %q, want context canceled cancel reason", tail)
	}
}

func TestHTTPTransportReturnsOnSSEReplyWhileStreamStaysOpen(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"ok\":true}}\n\n", testRPCID(body))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer srv.Close()
	defer close(stop)
	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	start := time.Now()
	resp, err := tr.RoundTrip(context.Background(), Request{Method: "ping"})
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if !strings.Contains(string(resp.Result), "\"ok\":true") {
		t.Fatalf("result = %s", resp.Result)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("RoundTrip waited %s for a stream that stayed open after the reply", elapsed)
	}
}

func TestClientCallToolTimeoutCancelsHTTPCall(t *testing.T) {
	callID := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
	stop := make(chan struct{})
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
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"tools": []map[string]any{{"name": "slow"}}}}))
		case "tools/call":
			select {
			case callID <- strings.TrimSpace(string(body.ID)):
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		case mcpCancelledMethod:
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	defer close(stop)
	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	start := time.Now()
	_, err := client.CallTool(context.Background(), "slow", nil, CallOptions{Timeout: 150 * time.Millisecond})
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "deadline exceeded")) {
		t.Fatalf("CallTool error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("CallTool with 150ms timeout took %s", elapsed)
	}
	var id string
	select {
	case id = <-callID:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive tools/call")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled for CallOptions.Timeout")
	}
	if got.requestID != id || !strings.Contains(got.reason, "context deadline exceeded") {
		t.Fatalf("cancel capture = %+v, want requestId %q and context deadline exceeded", got, id)
	}
}

func TestClientCallToolPassesTimeoutOption(t *testing.T) {
	mock := &kernelMockTransport{}
	var timeouts []time.Duration
	mock.roundTripFn = func(ctx context.Context, req Request) (Response, error) {
		switch req.Method {
		case "initialize":
			return Response{Result: kernelJSON(map[string]any{"protocolVersion": "2025-11-25"})}, nil
		case "tools/call":
			timeouts = append(timeouts, req.Timeout)
			return Response{Result: kernelJSON(map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})}, nil
		default:
			return Response{}, fmt.Errorf("unexpected method %q", req.Method)
		}
	}
	client := NewClient(mock, ClientOptions{})
	if _, err := client.CallTool(context.Background(), "work", nil, CallOptions{Timeout: 45 * time.Second}); err != nil {
		t.Fatalf("CallTool with timeout: %v", err)
	}
	if len(timeouts) != 1 || timeouts[0] != 45*time.Second {
		t.Fatalf("tools/call Request.Timeout = %v, want 45s", timeouts)
	}
	if _, err := client.CallTool(context.Background(), "work", nil, CallOptions{}); err != nil {
		t.Fatalf("CallTool without timeout: %v", err)
	}
	if len(timeouts) != 2 || timeouts[1] != 0 {
		t.Fatalf("default tools/call Request.Timeout = %v, want 0", timeouts)
	}
}

func TestHTTPTransportNilContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if body.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"ok": true}}))
	}))
	defer srv.Close()
	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	resp, err := tr.RoundTrip(nil, Request{Method: "ping"})
	if err != nil || !strings.Contains(string(resp.Result), "ok") {
		t.Fatalf("RoundTrip(nil ctx) = %s/%v", resp.Result, err)
	}
	if err := tr.Notify(nil, Notification{Method: "notifications/initialized"}); err != nil {
		t.Fatalf("Notify(nil ctx) = %v", err)
	}
}

func TestHTTPTransportHonorsRequestTimeout(t *testing.T) {
	callID := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
	stop := make(chan struct{})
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
		switch body.Method {
		case "tools/call":
			select {
			case callID <- strings.TrimSpace(string(body.ID)):
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		case mcpCancelledMethod:
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	defer close(stop)
	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	start := time.Now()
	_, err := tr.RoundTrip(context.Background(), Request{
		Method:  "tools/call",
		Params:  map[string]any{"name": "slow"},
		Timeout: 150 * time.Millisecond,
	})
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "deadline exceeded")) {
		t.Fatalf("RoundTrip error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("RoundTrip with 150ms timeout took %s", elapsed)
	}
	var id string
	select {
	case id = <-callID:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive tools/call")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled for a request timeout")
	}
	if got.requestID != id || got.reason != "timeout" {
		t.Fatalf("cancel capture = %+v, want requestId %q and reason timeout", got, id)
	}
}

func TestHTTPTransportTimeoutMidSSEStreamSendsCancel(t *testing.T) {
	callID := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
	stop := make(chan struct{})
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
		switch body.Method {
		case "tools/call":
			select {
			case callID <- strings.TrimSpace(string(body.ID)):
			default:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, ": working\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		case mcpCancelledMethod:
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	defer close(stop)
	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	start := time.Now()
	_, err := tr.RoundTrip(context.Background(), Request{
		Method:  "tools/call",
		Params:  map[string]any{"name": "slow"},
		Timeout: 150 * time.Millisecond,
	})
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "deadline exceeded")) {
		t.Fatalf("RoundTrip error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("RoundTrip with 150ms timeout took %s while reading an SSE stream", elapsed)
	}
	var id string
	select {
	case id = <-callID:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive tools/call")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled for an SSE stream timeout")
	}
	if got.requestID != id || got.reason != "timeout" {
		t.Fatalf("cancel capture = %+v, want requestId %q and reason timeout", got, id)
	}
}

func TestHTTPTransportExplicitTimeoutNotCutShortByResponseHeaderGuard(t *testing.T) {
	prev := mcpPrivateResponseHeaderTimeout
	mcpPrivateResponseHeaderTimeout = 150 * time.Millisecond
	t.Cleanup(func() { mcpPrivateResponseHeaderTimeout = prev })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if body.Method == mcpCancelledMethod {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		// A synchronous tool writes its JSON response headers only when the
		// work is done, after the shrunk built-in header guard has elapsed.
		time.Sleep(400 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"slow": true}}))
	}))
	defer srv.Close()

	tr := NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"})
	resp, err := tr.RoundTrip(context.Background(), Request{
		Method:  "tools/call",
		Params:  map[string]any{"name": "slow"},
		Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("RoundTrip with an explicit 3s timeout failed despite a %s header guard: %v", mcpPrivateResponseHeaderTimeout, err)
	}
	if !strings.Contains(string(resp.Result), "\"slow\":true") {
		t.Fatalf("result = %s", resp.Result)
	}

	// Without an explicit per-request timeout the built-in header guard still
	// bounds the wait for response headers.
	start := time.Now()
	_, err = tr.RoundTrip(context.Background(), Request{
		Method: "tools/call",
		Params: map[string]any{"name": "slow"},
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "timeout") {
		t.Fatalf("RoundTrip without an explicit timeout error = %v, want response header timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("default header guard took %s", elapsed)
	}
}

func TestClientCallToolTimeoutMidSSEStreamSendsCancel(t *testing.T) {
	callID := make(chan string, 1)
	cancelled := make(chan httpCancelledNotice, 1)
	stop := make(chan struct{})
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
		switch body.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(kernelJSON(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": map[string]any{"protocolVersion": "2025-11-25"}}))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			select {
			case callID <- strings.TrimSpace(string(body.ID)):
			default:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, ": working\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		case mcpCancelledMethod:
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			_ = json.Unmarshal(body.Params, &params)
			select {
			case cancelled <- httpCancelledNotice{
				requestID: strings.TrimSpace(string(params.RequestID)),
				reason:    params.Reason,
			}:
			default:
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected method "+body.Method, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	defer close(stop)
	client := NewClient(NewHTTPTransport(MCPServerConfig{EndpointURL: srv.URL, Transport: "streamable-http"}), ClientOptions{})
	start := time.Now()
	_, err := client.CallTool(context.Background(), "slow", nil, CallOptions{Timeout: 150 * time.Millisecond})
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "deadline exceeded")) {
		t.Fatalf("CallTool error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("CallTool with 150ms timeout took %s while reading an SSE stream", elapsed)
	}
	var id string
	select {
	case id = <-callID:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive tools/call")
	}
	var got httpCancelledNotice
	select {
	case got = <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive notifications/cancelled for an SSE stream timeout")
	}
	if got.requestID != id || !strings.Contains(got.reason, "context deadline exceeded") {
		t.Fatalf("cancel capture = %+v, want requestId %q and context deadline exceeded", got, id)
	}
}

func TestMCPRequestClientClearsResponseHeaderTimeout(t *testing.T) {
	for _, tc := range []struct {
		name       string
		publicOnly bool
	}{{"private", false}, {"public", true}} {
		client := pickMCPRequestClient(tc.publicOnly)
		if client.Timeout != 0 {
			t.Fatalf("%s request client Timeout = %v, want 0", tc.name, client.Timeout)
		}
		tr, ok := client.Transport.(*http.Transport)
		if !ok || tr == nil {
			t.Fatalf("%s request client does not use *http.Transport", tc.name)
		}
		if tr.ResponseHeaderTimeout != 0 {
			t.Fatalf("%s request client ResponseHeaderTimeout = %v, want 0 (context deadline bounds it)", tc.name, tr.ResponseHeaderTimeout)
		}
		if tr.Proxy != nil {
			t.Fatalf("%s request client must not use an environment proxy", tc.name)
		}
		if tr.DialContext == nil || client.CheckRedirect == nil {
			t.Fatalf("%s request client lost its dial/redirect guards", tc.name)
		}
		def, ok := pickMCPClient(tc.publicOnly).Transport.(*http.Transport)
		if !ok || def == nil || def.ResponseHeaderTimeout <= 0 {
			t.Fatalf("%s default client lost its response-header guard", tc.name)
		}
	}
}

func TestStdioProgressCallbackFinishesBeforeRoundTripReturns(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.GracePeriod = 200 * time.Millisecond
	tr := startStdioTestTransport(t, cfg)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseCallback := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseCallback)
	errCh := make(chan error, 1)
	go func() {
		_, err := tr.RoundTrip(context.Background(), Request{
			Method: "tools/call",
			Params: map[string]any{
				"name":      "progress",
				"arguments": map[string]any{"count": 1, "hang_ms": 60000},
				"_meta":     map[string]any{"progressToken": "tok-callback"},
			},
			ProgressToken: json.RawMessage(`"tok-callback"`),
			OnProgress: func(ProgressNotification) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
			},
			Timeout: 150 * time.Millisecond,
		})
		errCh <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("progress callback did not start")
	}
	// The 150ms request timeout has expired while the callback is still
	// blocked. RoundTrip must wait for the callback instead of returning
	// while the callback may still touch caller state.
	select {
	case err := <-errCh:
		t.Fatalf("RoundTrip returned while progress callback was still running: %v", err)
	case <-time.After(350 * time.Millisecond):
	}
	releaseCallback()
	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "timeout waiting for response") {
			t.Fatalf("RoundTrip error = %v, want timeout", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RoundTrip did not return after the progress callback finished")
	}
}
