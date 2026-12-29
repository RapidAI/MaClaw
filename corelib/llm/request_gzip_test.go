package llm

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func TestRequestGzipCapabilityDiscoveryAndCompression(t *testing.T) {
	ResetRequestGzipCapabilities()
	t.Cleanup(ResetRequestGzipCapabilities)

	hubStatusURL := "https://hub.example.com/api/llm/service/status"
	hubResponsesURL := "https://hub.example.com/api/llm/v1/responses"
	hubChatURL := "https://hub.example.com/api/llm/v1/chat/completions"
	thirdPartyURL := "https://api.openai.com/v1/chat/completions"
	agentShareURL := "https://share.example.com/api/v1/agent-share/chat/completions"

	if ShouldCompressRequestBody(hubResponsesURL) {
		t.Fatal("hub endpoint should not compress before server advertises gzip capability")
	}
	if ShouldCompressRequestBody(thirdPartyURL) {
		t.Fatal("third-party OpenAI endpoint should never compress")
	}
	if !ShouldCompressRequestBody(agentShareURL) {
		t.Fatal("agent-share endpoint should always allow gzip compression")
	}

	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set(llmpool.RequestEncodingHeader, "gzip")
	ObserveRequestGzipCapability(hubStatusURL, resp)

	if !ShouldCompressRequestBody(hubResponsesURL) || !ShouldCompressRequestBody(hubChatURL) {
		t.Fatal("expected Hub /api/llm/v1/* endpoints to enable gzip after status response advertisement")
	}
	if ShouldCompressRequestBody(thirdPartyURL) {
		t.Fatal("advertising on Hub origin must not affect third-party origins")
	}

	largeBody := []byte(`{"model":"auto","input":"` + strings.Repeat("maclaw prompt payload ", 100) + `"}`)
	wire, gz := MaybeCompressRequestBody(hubResponsesURL, largeBody)
	if !gz || len(wire) >= len(largeBody) {
		t.Fatalf("expected compressed Hub payload, gz=%v wire=%d raw=%d", gz, len(wire), len(largeBody))
	}

	smallBody := []byte(`{"model":"auto","input":"hi"}`)
	if wireSmall, gzSmall := MaybeCompressRequestBody(hubResponsesURL, smallBody); gzSmall || !bytes.Equal(wireSmall, smallBody) {
		t.Fatalf("expected small body to remain uncompressed, gz=%v", gzSmall)
	}
}

func TestDoWithGzipFallbackRetriesUncompressedWhenServerLacksSupport(t *testing.T) {
	ResetRequestGzipCapabilities()
	t.Cleanup(ResetRequestGzipCapabilities)

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			if r.Header.Get("Content-Encoding") != "gzip" {
				t.Errorf("attempt 1 Content-Encoding = %q, want gzip", r.Header.Get("Content-Encoding"))
			}
			// Simulate an older Hub that rejects gzip and does not advertise support.
			http.Error(w, "unsupported encoding", http.StatusUnsupportedMediaType)
			return
		}
		if r.Header.Get("Content-Encoding") != "" {
			t.Errorf("attempt 2 Content-Encoding = %q, want empty", r.Header.Get("Content-Encoding"))
		}
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	endpoint := srv.URL + "/api/llm/v1/responses"
	seedResp := &http.Response{Header: http.Header{}}
	seedResp.Header.Set(llmpool.RequestEncodingHeader, "gzip")
	ObserveRequestGzipCapability(endpoint, seedResp)

	rawBody := []byte(`{"model":"auto","input":"` + strings.Repeat("fallback test payload ", 100) + `"}`)
	wireBody, gz := MaybeCompressRequestBody(endpoint, rawBody)
	if !gz {
		t.Fatal("expected body to be compressed on first attempt")
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")

	resp, err := DoWithGzipFallback(srv.Client(), req, rawBody)
	if err != nil {
		t.Fatalf("DoWithGzipFallback error: %v", err)
	}
	defer resp.Body.Close()
	gotBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBody, rawBody) {
		t.Fatalf("status=%d bodyLen=%d want 200/%d", resp.StatusCode, len(gotBody), len(rawBody))
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts=%d, want 2", attempts.Load())
	}
	if ShouldCompressRequestBody(endpoint) {
		t.Fatal("expected gzip capability to be invalidated after fallback")
	}
}

func TestDoWithGzipFallbackDoesNotRetryApplication400WhenServerAdvertisesGzip(t *testing.T) {
	ResetRequestGzipCapabilities()
	t.Cleanup(ResetRequestGzipCapabilities)

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		http.Error(w, "bad model parameter", http.StatusBadRequest)
	}))
	defer srv.Close()

	endpoint := srv.URL + "/api/llm/v1/chat/completions"
	seedResp := &http.Response{Header: http.Header{}}
	seedResp.Header.Set(llmpool.RequestEncodingHeader, "gzip")
	ObserveRequestGzipCapability(endpoint, seedResp)

	rawBody := []byte(`{"model":"invalid","messages":[{"role":"user","content":"` + strings.Repeat("abc ", 400) + `"}]}`)
	wireBody, gz := MaybeCompressRequestBody(endpoint, rawBody)
	if !gz {
		t.Fatal("expected compressed body")
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Encoding", "gzip")

	resp, err := DoWithGzipFallback(srv.Client(), req, rawBody)
	if err != nil {
		t.Fatalf("DoWithGzipFallback error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts=%d, want 1 (must not retry application 400)", attempts.Load())
	}
	if !ShouldCompressRequestBody(endpoint) {
		t.Fatal("capability should stay cached when server still advertises gzip")
	}
}

func TestHubLLMGzipStaysUnderToolSurfaceGate(t *testing.T) {
	ResetRequestGzipCapabilities()
	t.Cleanup(ResetRequestGzipCapabilities)

	recorded := make(chan recordedAgentShareRequest, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		recordAgentShareRequest(t, r, recorded)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp-1","output":[]}`))
	}))
	defer srv.Close()

	endpoint := srv.URL + "/api/llm/v1/responses"
	seedResp := &http.Response{Header: http.Header{}}
	seedResp.Header.Set(llmpool.RequestEncodingHeader, "gzip")
	ObserveRequestGzipCapability(endpoint, seedResp)

	rawBody := []byte(`{"model":"auto","input":"` + strings.Repeat("hub official responses payload ", 80) + `"}`)
	gate := &fakeToolSurfaceGate{next: srv.Client().Transport}
	client := &http.Client{Transport: gate}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := DoWithGzipFallback(client, req, rawBody)
	if err != nil {
		t.Fatalf("DoWithGzipFallback error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	if gate.calls != 1 {
		t.Fatalf("gate.calls=%d, want 1", gate.calls)
	}
	if !bytes.Equal(gate.verified, rawBody) {
		t.Fatalf("gate verified bytes did not match canonical JSON")
	}
	rec := <-recorded
	if rec.encoding != "gzip" {
		t.Fatalf("wire Content-Encoding=%q, want gzip", rec.encoding)
	}
	if !bytes.Equal(rec.decoded, rawBody) {
		t.Fatalf("gunzipped wire body differs from canonical JSON")
	}
}
