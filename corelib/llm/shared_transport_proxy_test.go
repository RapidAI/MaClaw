package llm

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
)

func TestHTTPClientForRequestContextInheritsSharedLLMTransport(t *testing.T) {
	t.Cleanup(func() {
		SetProxy(proxyutil.Config{})
	})
	SetProxy(proxyutil.Config{
		Enabled:  true,
		Protocol: "http",
		Host:     "127.0.0.1",
		Port:     "7891",
	})

	bare := &http.Client{Timeout: 5 * time.Second}
	got := HTTPClientForRequestContext(context.Background(), bare)
	if got == bare {
		t.Fatal("expected shallow clone when Transport is nil")
	}
	if got.Timeout != 5*time.Second {
		t.Fatalf("Timeout = %v, want 5s", got.Timeout)
	}
	tr, ok := got.Transport.(*http.Transport)
	if !ok || tr != sharedLLMTransport {
		t.Fatalf("Transport = %T, want sharedLLMTransport", got.Transport)
	}
	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com", Path: "/v1/chat/completions"}}
	proxyURL, err := tr.Proxy(req)
	if err != nil || proxyURL == nil || proxyURL.Host != "127.0.0.1:7891" {
		t.Fatalf("Proxy(req) = (%v, %v), want 127.0.0.1:7891", proxyURL, err)
	}

	customRT := &http.Transport{}
	customClient := &http.Client{Timeout: 3 * time.Second, Transport: customRT}
	gotCustom := HTTPClientForRequestContext(context.Background(), customClient)
	if gotCustom.Transport != customRT {
		t.Fatal("custom Transport must be preserved")
	}
}
