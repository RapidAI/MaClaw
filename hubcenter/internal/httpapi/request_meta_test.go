package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func newClientIPRequest(remoteAddr string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func TestClientIPFromRequestIgnoresForwardedHeadersFromUntrustedPeer(t *testing.T) {
	t.Setenv(trustedProxiesEnv, "")

	req := newClientIPRequest("203.0.113.9:4567", map[string]string{
		"X-Forwarded-For": "198.51.100.1",
		"X-Real-IP":       "198.51.100.2",
	})
	if got := clientIPFromRequest(req); got != "203.0.113.9" {
		t.Fatalf("clientIPFromRequest() = %q, want %q", got, "203.0.113.9")
	}
}

func TestClientIPFromRequestTrustsLoopbackProxy(t *testing.T) {
	t.Setenv(trustedProxiesEnv, "")

	req := newClientIPRequest("127.0.0.1:1234", map[string]string{
		"X-Forwarded-For": "198.51.100.1, 203.0.113.5, 127.0.0.1",
	})
	if got := clientIPFromRequest(req); got != "203.0.113.5" {
		t.Fatalf("clientIPFromRequest() = %q, want right-most non-proxy address %q", got, "203.0.113.5")
	}

	ipv6 := newClientIPRequest("[::1]:1234", map[string]string{
		"X-Forwarded-For": "198.51.100.77",
	})
	if got := clientIPFromRequest(ipv6); got != "198.51.100.77" {
		t.Fatalf("clientIPFromRequest(ipv6 loopback) = %q, want %q", got, "198.51.100.77")
	}

	realIP := newClientIPRequest("127.0.0.1:1234", map[string]string{
		"X-Real-IP": "198.51.100.7",
	})
	if got := clientIPFromRequest(realIP); got != "198.51.100.7" {
		t.Fatalf("clientIPFromRequest(X-Real-IP) = %q, want %q", got, "198.51.100.7")
	}

	noHeaders := newClientIPRequest("127.0.0.1:1234", nil)
	if got := clientIPFromRequest(noHeaders); got != "127.0.0.1" {
		t.Fatalf("clientIPFromRequest(no headers) = %q, want %q", got, "127.0.0.1")
	}
}

func TestClientIPFromRequestMalformedForwardedChainFallsBackToPeer(t *testing.T) {
	t.Setenv(trustedProxiesEnv, "")

	req := newClientIPRequest("127.0.0.1:1234", map[string]string{
		"X-Forwarded-For": "not-an-ip",
	})
	if got := clientIPFromRequest(req); got != "127.0.0.1" {
		t.Fatalf("clientIPFromRequest() = %q, want peer %q", got, "127.0.0.1")
	}

	badRealIP := newClientIPRequest("127.0.0.1:1234", map[string]string{
		"X-Real-IP": "not-an-ip",
	})
	if got := clientIPFromRequest(badRealIP); got != "127.0.0.1" {
		t.Fatalf("clientIPFromRequest(bad X-Real-IP) = %q, want peer %q", got, "127.0.0.1")
	}
}

func TestClientIPFromRequestHonorsTrustedProxiesEnv(t *testing.T) {
	t.Setenv(trustedProxiesEnv, "10.0.0.0/8, 172.16.0.1")

	req := newClientIPRequest("10.1.2.3:8080", map[string]string{
		"X-Forwarded-For": "198.51.100.1, 10.9.8.7",
	})
	if got := clientIPFromRequest(req); got != "198.51.100.1" {
		t.Fatalf("clientIPFromRequest() = %q, want %q", got, "198.51.100.1")
	}

	exact := newClientIPRequest("172.16.0.1:8080", map[string]string{
		"X-Real-IP": "198.51.100.9",
	})
	if got := clientIPFromRequest(exact); got != "198.51.100.9" {
		t.Fatalf("clientIPFromRequest(exact proxy) = %q, want %q", got, "198.51.100.9")
	}

	untrusted := newClientIPRequest("192.0.2.10:8080", map[string]string{
		"X-Forwarded-For": "198.51.100.11",
	})
	if got := clientIPFromRequest(untrusted); got != "192.0.2.10" {
		t.Fatalf("clientIPFromRequest(untrusted peer) = %q, want %q", got, "192.0.2.10")
	}
}
