package llm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// fakeToolSurfaceGate stands in for the host receipt gate
// (corelib/agent's toolSurfaceReceiptRoundTripper): it parses the outbound
// body as JSON and fails closed when the body is not JSON. An encoder
// installed ABOVE the gate (pre-compressed request bytes) therefore gets
// rejected with the exact production error before anything is sent.
type fakeToolSurfaceGate struct {
	next     http.RoundTripper
	verified []byte
	calls    int
}

func (g *fakeToolSurfaceGate) RoundTrip(req *http.Request) (*http.Response, error) {
	g.calls++
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	_ = req.Body.Close()
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("surface_integrity_failure: invalid outbound request JSON")
	}
	g.verified = append([]byte(nil), body...)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = nil
	return g.next.RoundTrip(req)
}

func (g *fakeToolSurfaceGate) ToolSurfaceNext() http.RoundTripper { return g.next }

func (g *fakeToolSurfaceGate) SetToolSurfaceNext(next http.RoundTripper) { g.next = next }

type recordedAgentShareRequest struct {
	path     string
	encoding string
	raw      []byte
	decoded  []byte
}

func agentShareGzipTestBody(t *testing.T, model string, stream bool) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]interface{}{
		"model":  model,
		"stream": stream,
		"messages": []interface{}{map[string]interface{}{
			"role":    "user",
			"content": strings.Repeat("杭州今天天气怎么样？", 80),
		}},
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	if len(body) < agentShareMinGzipBodyBytes {
		t.Fatalf("test body is %d bytes, want >= %d to exercise gzip", len(body), agentShareMinGzipBodyBytes)
	}
	return body
}

func recordAgentShareRequest(t *testing.T, r *http.Request, recorded chan<- recordedAgentShareRequest) {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request body: %v", err)
	}
	rec := recordedAgentShareRequest{path: r.URL.Path, encoding: r.Header.Get("Content-Encoding"), raw: raw}
	if rec.encoding == "gzip" {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Errorf("gzip reader: %v", err)
		} else {
			rec.decoded, err = io.ReadAll(gz)
			if err != nil {
				t.Errorf("read gzip body: %v", err)
			}
			_ = gz.Close()
		}
	} else {
		rec.decoded = raw
	}
	recorded <- rec
}

// Non-streaming SDK raw path: the gate must verify canonical JSON, and the
// wire body below the gate must be gzip with the same JSON after gunzip.
func TestOpenAISDKChatRawAgentShareGzipStaysUnderToolSurfaceGate(t *testing.T) {
	recorded := make(chan recordedAgentShareRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordAgentShareRequest(t, r, recorded)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/api/v1/agent-share/v1", Key: "macl-test", Model: "vendor/GLM-5.3-Flash"}
	body := agentShareGzipTestBody(t, cfg.Model, false)
	gate := &fakeToolSurfaceGate{next: srv.Client().Transport}
	client := &http.Client{Transport: gate}

	raw, status, err := openAISDKChatRaw(context.Background(), cfg, body, client)
	if err != nil {
		t.Fatalf("openAISDKChatRaw: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !json.Valid(raw) {
		t.Fatalf("response body is not JSON: %s", raw)
	}
	if gate.calls != 1 {
		t.Fatalf("tool-surface gate calls = %d, want 1", gate.calls)
	}
	if string(gate.verified) != string(body) {
		t.Fatalf("gate verified body = %s, want the canonical request JSON", gate.verified)
	}
	rec := <-recorded
	if !strings.HasSuffix(rec.path, "/api/v1/agent-share/v1/chat/completions") {
		t.Fatalf("path = %q", rec.path)
	}
	if rec.encoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.encoding)
	}
	if len(rec.raw) >= len(body) {
		t.Fatalf("wire body = %d bytes, original = %d; gzip did not shrink the body", len(rec.raw), len(body))
	}
	if !bytes.Equal(rec.decoded, body) {
		t.Fatalf("gunzipped wire body differs from verified JSON")
	}
}

// Streaming path: same contract, the Accept: text/event-stream request must
// also pass the gate as JSON and leave the process gzip-compressed.
func TestOpenAIHTTPChatStreamAgentShareGzipStaysUnderToolSurfaceGate(t *testing.T) {
	recorded := make(chan recordedAgentShareRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordAgentShareRequest(t, r, recorded)
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-test\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/api/v1/agent-share/v1", Key: "macl-test", Model: "vendor/GLM-5.3-Flash"}
	body := agentShareGzipTestBody(t, cfg.Model, true)
	gate := &fakeToolSurfaceGate{next: srv.Client().Transport}
	client := &http.Client{Transport: gate}

	var streamed strings.Builder
	_, status, _, err := openAIHTTPChatStream(context.Background(), cfg, body, client, func(token string) { streamed.WriteString(token) }, nil)
	if err != nil {
		t.Fatalf("openAIHTTPChatStream: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if streamed.String() != "ok" {
		t.Fatalf("streamed = %q, want ok", streamed.String())
	}
	if gate.calls != 1 {
		t.Fatalf("tool-surface gate calls = %d, want 1", gate.calls)
	}
	if string(gate.verified) != string(body) {
		t.Fatalf("gate verified body = %s, want the canonical request JSON", gate.verified)
	}
	rec := <-recorded
	if rec.encoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.encoding)
	}
	if !bytes.Equal(rec.decoded, body) {
		t.Fatalf("gunzipped wire body differs from verified JSON")
	}
}

// Without a tool-surface gate (probes, summaries, non-loop callers) the
// compressor wraps the transport directly, and still gzips only large Agent
// Share POST bodies.
func TestAgentShareGzipWithoutGateOnlyCompressesLargeAgentShareBodies(t *testing.T) {
	cases := []struct {
		name     string
		urlPath  string
		bodySize int
		wantGzip bool
	}{
		{name: "large agent-share body", urlPath: "/api/v1/agent-share/v1/chat/completions", bodySize: 4096, wantGzip: true},
		{name: "small agent-share body", urlPath: "/api/v1/agent-share/v1/chat/completions", bodySize: 512, wantGzip: false},
		{name: "large non-agent-share body", urlPath: "/v1/chat/completions", bodySize: 4096, wantGzip: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorded := make(chan recordedAgentShareRequest, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordAgentShareRequest(t, r, recorded)
				_, _ = w.Write([]byte(`{"id":"chatcmpl-test","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			}))
			defer srv.Close()

			cfg := corelib.MaclawLLMConfig{URL: srv.URL + strings.TrimSuffix(tc.urlPath, "/chat/completions"), Key: "test-key", Model: "test-model"}
			body, err := json.Marshal(map[string]interface{}{
				"model":    "test-model",
				"messages": []interface{}{map[string]interface{}{"role": "user", "content": strings.Repeat("x", tc.bodySize)}},
			})
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			if _, _, err := openAISDKChatRaw(context.Background(), cfg, body, srv.Client()); err != nil {
				t.Fatalf("openAISDKChatRaw: %v", err)
			}
			rec := <-recorded
			gotGzip := rec.encoding == "gzip"
			if gotGzip != tc.wantGzip {
				t.Fatalf("Content-Encoding = %q, want gzip=%v", rec.encoding, tc.wantGzip)
			}
			if tc.wantGzip && !bytes.Equal(rec.decoded, body) {
				t.Fatalf("gunzipped wire body differs from original JSON")
			}
			if !tc.wantGzip && !bytes.Equal(rec.raw, body) {
				t.Fatalf("wire body changed for an uncompressed request")
			}
		})
	}
}

// Repeated wraps on the same gate client (retries reusing a request-local
// receipt client) must not stack compressors.
func TestWrapAgentShareGzipTransportDoesNotStackUnderGate(t *testing.T) {
	gate := &fakeToolSurfaceGate{next: http.DefaultTransport}
	client := &http.Client{Transport: gate}
	for i := 0; i < 3; i++ {
		client = wrapAgentShareGzipTransport(client, "https://hub.example/api/v1/agent-share/v1/chat/completions")
	}
	first, ok := gate.ToolSurfaceNext().(*agentShareGzipTransport)
	if !ok {
		t.Fatalf("gate next = %T, want *agentShareGzipTransport", gate.ToolSurfaceNext())
	}
	if first.next != http.DefaultTransport {
		t.Fatalf("gate next chain = %T, want the original transport", first.next)
	}
	if wrapped := wrapAgentShareGzipTransport(client, "https://api.example.com/v1/chat/completions"); wrapped.Transport != gate {
		t.Fatalf("non agent-share endpoint was wrapped: %T", wrapped.Transport)
	}
}

// The compressor must not re-arm a replay hook the gate deliberately removed.
func TestAgentShareGzipTransportKeepsGateBodyNonReplayable(t *testing.T) {
	body := agentShareGzipTestBody(t, "vendor/GLM-5.3-Flash", false)
	var seenEncoding string
	var seenGetBody func() (io.ReadCloser, error)
	var seenDecoded []byte
	base := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		seenEncoding = req.Header.Get("Content-Encoding")
		seenGetBody = req.GetBody
		raw, _ := io.ReadAll(req.Body)
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		seenDecoded, _ = io.ReadAll(gz)
		_ = gz.Close()
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	request, err := http.NewRequest(http.MethodPost, "https://hub.example/api/v1/agent-share/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = int64(len(body))
	request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	response, err := (&agentShareGzipTransport{next: base}).RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if seenEncoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", seenEncoding)
	}
	if seenGetBody != nil {
		t.Fatal("gzip transport restored GetBody for a gate-verified request")
	}
	if !bytes.Equal(seenDecoded, body) {
		t.Fatal("gunzipped wire body differs from original JSON")
	}
}
