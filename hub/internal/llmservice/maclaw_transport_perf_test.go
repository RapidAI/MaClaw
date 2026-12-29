package llmservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func TestMaClawProviderClientReusesSingleTCPConnectionAcrossStreamAndQuote(t *testing.T) {
	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		switch r.URL.Path {
		case "/api/llm/v1/authorization":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"authorized":true,"credits_remaining":1000}`))
		case "/api/llm/v1/quotes":
			_, _ = llmpool.ReadHTTPRequestBody(r, 1<<20)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(llmpool.QuoteBodyReuseHeader, "1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "q_reuse_conn",
				"quote": map[string]any{
					"provider_id":         "p1",
					"upstream_model":      "m1",
					"service_group_id":    "g1",
					"provider_multiplier": 1,
					"expires_at":          time.Now().UTC().Add(time.Minute),
				},
			})
		case "/api/llm/v1/chat/completions":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	client := NewMaClawProviderClient(MaClawProviderConfig{
		HubCenterURL: srv.URL,
		HubID:        "hub-1",
		MachineToken: "secret",
	})
	defer client.Close()

	ctx := WithOfficialForwardMeta(context.Background(), OfficialForwardMeta{RequestID: "req-conn-1"})
	if _, err := client.QueryAuthorization(ctx, "tenant-1"); err != nil {
		t.Fatalf("QueryAuthorization: %v", err)
	}

	body := []byte(`{"model":"auto","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("reuse tcp conn ", 80) + `"}]}`)
	quote, err := client.Quote(ctx, body, "tenant-1", "g1")
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	resp, err := client.ForwardStreamWithQuote(ctx, quote, body, "tenant-1", "g1")
	if err != nil {
		t.Fatalf("ForwardStreamWithQuote: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	for i := 0; i < 3; i++ {
		sresp, err := client.ForwardStream(ctx, body, "tenant-1", "g1")
		if err != nil {
			t.Fatalf("ForwardStream %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, sresp.Body)
		_ = sresp.Body.Close()
	}

	if got := newConns.Load(); got != 1 {
		t.Fatalf("expected 1 pooled TCP connection across auth+quote+4 streams, got %d new connections", got)
	}
}

func TestMaClawProviderClientGzipNegotiationAndFallback(t *testing.T) {
	var rejectGzip atomic.Bool
	var sawGzipQuote atomic.Bool
	var streamAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/llm/v1/authorization":
			w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"authorized":true}`))
		case "/api/llm/v1/quotes":
			w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
			if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
				sawGzipQuote.Store(true)
			}
			decoded, err := llmpool.ReadHTTPRequestBody(r, 1<<20)
			if err != nil || !strings.Contains(string(decoded), "compress me") {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "q_gz",
				"quote": map[string]any{
					"provider_id":         "p1",
					"upstream_model":      "m1",
					"provider_multiplier": 1,
					"expires_at":          time.Now().UTC().Add(time.Minute),
				},
			})
		case "/api/llm/v1/chat/completions":
			n := streamAttempts.Add(1)
			if rejectGzip.Load() && strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
				// Simulate downgrade to an older HubCenter that does not advertise gzip.
				http.Error(w, "unsupported content-encoding", http.StatusUnsupportedMediaType)
				return
			}
			if n == 2 && r.Header.Get("Content-Encoding") != "" {
				t.Errorf("fallback attempt expected empty Content-Encoding, got %q", r.Header.Get("Content-Encoding"))
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "compress me") {
				http.Error(w, "missing body", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewMaClawProviderClient(MaClawProviderConfig{
		HubCenterURL: srv.URL,
		HubID:        "hub-1",
		MachineToken: "secret",
	})
	defer client.Close()

	ctx := WithOfficialForwardMeta(context.Background(), OfficialForwardMeta{RequestID: "req-gz-1"})
	if _, err := client.QueryAuthorization(ctx, "tenant-1"); err != nil {
		t.Fatalf("QueryAuthorization: %v", err)
	}

	largeBody := []byte(`{"model":"auto","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("compress me ", 150) + `"}]}`)
	if _, err := client.Quote(ctx, largeBody, "tenant-1"); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if !sawGzipQuote.Load() {
		t.Fatal("expected Quote request to send Content-Encoding: gzip after authorization advertised gzip")
	}

	rejectGzip.Store(true)
	resp, err := client.ForwardStream(ctx, largeBody, "tenant-1")
	if err != nil {
		t.Fatalf("ForwardStream with fallback: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	if streamAttempts.Load() != 2 {
		t.Fatalf("streamAttempts=%d, want 2 (gzip rejected then uncompressed retry)", streamAttempts.Load())
	}
}

func TestMaClawProviderClientQuoteBodyReuseAndEvictionFallback(t *testing.T) {
	body := []byte(`{"model":"auto","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("zero-body-reuse ", 120) + `"}]}`)
	sum := sha256.Sum256(body)
	wantDigest := hex.EncodeToString(sum[:])

	var forceEvict atomic.Bool
	var completionCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		switch r.URL.Path {
		case "/api/llm/v1/quotes":
			_, _ = llmpool.ReadHTTPRequestBody(r, 1<<20)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(llmpool.QuoteBodyReuseHeader, "1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "q_body_reuse",
				"quote": map[string]any{
					"provider_id":         "p1",
					"upstream_model":      "m1",
					"provider_multiplier": 1,
					"expires_at":          time.Now().UTC().Add(time.Minute),
				},
			})
		case "/api/llm/v1/chat/completions":
			completionCalls.Add(1)
			if r.Header.Get(llmpool.PricingQuoteHeader) != "q_body_reuse" {
				http.Error(w, "missing quote token", http.StatusConflict)
				return
			}
			if r.Header.Get(llmpool.QuoteBodyReuseHeader) == "1" {
				rawWire, _ := io.ReadAll(r.Body)
				if len(rawWire) != 0 {
					t.Errorf("expected 0-byte body with quote body reuse, got %d bytes", len(rawWire))
				}
				if gotDigest := r.Header.Get(llmpool.RequestDigestHeader); gotDigest != wantDigest {
					t.Errorf("digest = %q, want %q", gotDigest, wantDigest)
				}
				if forceEvict.Load() {
					w.Header().Set(llmpool.QuoteBodyRequiredHeader, "1")
					http.Error(w, "cached body evicted", http.StatusPreconditionFailed)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"reused\"}}]}\n\ndata: [DONE]\n\n"))
				return
			}
			// Full-body retry after 412 eviction.
			decoded, err := llmpool.ReadHTTPRequestBody(r, 1<<20)
			if err != nil || !bytes.Equal(decoded, body) {
				t.Errorf("retry full body mismatch: err=%v len=%d", err, len(decoded))
				http.Error(w, "bad retry body", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"resent"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewMaClawProviderClient(MaClawProviderConfig{
		HubCenterURL: srv.URL,
		HubID:        "hub-1",
		MachineToken: "secret",
	})
	defer client.Close()

	ctx := WithOfficialForwardMeta(context.Background(), OfficialForwardMeta{RequestID: "req-reuse-1"})
	quote, err := client.Quote(ctx, body, "tenant-1")
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}

	// Happy path: zero-body stream request succeeds in 1 call.
	resp, err := client.ForwardStreamWithQuote(ctx, quote, body, "tenant-1")
	if err != nil {
		t.Fatalf("ForwardStreamWithQuote: %v", err)
	}
	payload, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(payload), "reused") {
		t.Fatalf("stream status=%d body=%s", resp.StatusCode, payload)
	}
	if completionCalls.Load() != 1 {
		t.Fatalf("completionCalls=%d, want 1", completionCalls.Load())
	}

	// Eviction path: 412 + X-MaClaw-Quote-Body-Required: 1 triggers full-body resend with same quote.
	forceEvict.Store(true)
	completionCalls.Store(0)
	quote2, err := client.Quote(ctx, body, "tenant-1")
	if err != nil {
		t.Fatalf("Quote 2: %v", err)
	}
	res, err := client.ForwardDetailedWithQuote(ctx, quote2, body, "tenant-1")
	if err != nil {
		t.Fatalf("ForwardDetailedWithQuote after 412: %v", err)
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(string(res.Body), "resent") {
		t.Fatalf("ForwardWithQuote result status=%d body=%s", res.StatusCode, res.Body)
	}
	if completionCalls.Load() != 2 {
		t.Fatalf("expected 2 completion calls (412 then full-body resend), got %d", completionCalls.Load())
	}
}

func TestNonStreamHTTPClientFromClearsHeaderTimeoutAndReusesPool(t *testing.T) {
	base := &http.Client{
		Timeout:   600 * time.Second,
		Transport: newOfficialHubCenterTransport(defaultOfficialResponseHeaderTimeout),
	}
	c1 := nonStreamHTTPClientFrom(base)
	c2 := nonStreamHTTPClientFrom(base)
	t1, ok1 := c1.Transport.(*http.Transport)
	t2, ok2 := c2.Transport.(*http.Transport)
	if !ok1 || !ok2 {
		t.Fatalf("expected *http.Transport, got %T and %T", c1.Transport, c2.Transport)
	}
	if t1.ResponseHeaderTimeout != 0 {
		t.Fatalf("non-stream ResponseHeaderTimeout = %s, want 0 (bounded by 600s Client.Timeout)", t1.ResponseHeaderTimeout)
	}
	if t1 != t2 {
		t.Fatal("expected nonStreamHTTPClientFrom to reuse cached transport across calls")
	}
	if base.Transport.(*http.Transport).ResponseHeaderTimeout != defaultOfficialResponseHeaderTimeout {
		t.Fatal("base transport must not be mutated")
	}
}
