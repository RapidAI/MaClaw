package llmpool

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompressRequestBodyGzipThresholdAndRoundTrip(t *testing.T) {
	small := []byte(`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	if out, ok := CompressRequestBodyGzip(small); ok || !bytes.Equal(out, small) {
		t.Fatalf("small body should not be compressed: ok=%v len=%d", ok, len(out))
	}

	large := []byte(`{"model":"auto","messages":[{"role":"user","content":"` + strings.Repeat("hello maclaw transport ", 120) + `"}]}`)
	compressed, ok := CompressRequestBodyGzip(large)
	if !ok {
		t.Fatalf("expected large JSON body (%d bytes) to compress", len(large))
	}
	if len(compressed) >= len(large) {
		t.Fatalf("expected compressed len (%d) < original len (%d)", len(compressed), len(large))
	}

	req := httptest.NewRequest(http.MethodPost, "http://hub.local/api/llm/v1/chat/completions", bytes.NewReader(compressed))
	req.Header.Set("Content-Encoding", "gzip")
	decoded, err := ReadHTTPRequestBody(req, 1<<20)
	if err != nil {
		t.Fatalf("ReadHTTPRequestBody gzip failed: %v", err)
	}
	if !bytes.Equal(decoded, large) {
		t.Fatalf("round-trip mismatch: got %d bytes, want %d bytes", len(decoded), len(large))
	}

	incompressible := make([]byte, 2048)
	if _, err := rand.Read(incompressible); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	if out, ok := CompressRequestBodyGzip(incompressible); ok || !bytes.Equal(out, incompressible) {
		t.Fatalf("incompressible body should fall back to original bytes: ok=%v", ok)
	}
}

func TestReadHTTPRequestBodyEncodingsAndLimits(t *testing.T) {
	plain := []byte(`{"ok":true}`)
	for _, enc := range []string{"", "identity", "IDENTITY"} {
		req := httptest.NewRequest(http.MethodPost, "http://hub.local/test", bytes.NewReader(plain))
		if enc != "" {
			req.Header.Set("Content-Encoding", enc)
		}
		got, err := ReadHTTPRequestBody(req, 1024)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("enc=%q: got=%q err=%v", enc, got, err)
		}
	}

	badEncReq := httptest.NewRequest(http.MethodPost, "http://hub.local/test", bytes.NewReader(plain))
	badEncReq.Header.Set("Content-Encoding", "br")
	if _, err := ReadHTTPRequestBody(badEncReq, 1024); !errors.Is(err, ErrUnsupportedContentEncoding) {
		t.Fatalf("expected ErrUnsupportedContentEncoding, got %v", err)
	}

	invalidGzipReq := httptest.NewRequest(http.MethodPost, "http://hub.local/test", bytes.NewReader(plain))
	invalidGzipReq.Header.Set("Content-Encoding", "gzip")
	if _, err := ReadHTTPRequestBody(invalidGzipReq, 1024); err == nil {
		t.Fatalf("expected error for invalid gzip payload")
	}

	oversizedPlainReq := httptest.NewRequest(http.MethodPost, "http://hub.local/test", bytes.NewReader(bytes.Repeat([]byte("x"), 2048)))
	if _, err := ReadHTTPRequestBody(oversizedPlainReq, 1024); !errors.Is(err, ErrRequestBodyTooLarge) {
		t.Fatalf("expected ErrRequestBodyTooLarge for oversized plain body, got %v", err)
	}

	// Zip-bomb protection: small compressed payload that expands past maxBytes.
	var bomb bytes.Buffer
	gz := gzip.NewWriter(&bomb)
	if _, err := gz.Write(bytes.Repeat([]byte("A"), 64*1024)); err != nil {
		t.Fatalf("gz.Write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gz.Close: %v", err)
	}
	if bomb.Len() >= 4096 {
		t.Fatalf("expected compressed bomb < 4096 bytes, got %d", bomb.Len())
	}
	bombReq := httptest.NewRequest(http.MethodPost, "http://hub.local/test", bytes.NewReader(bomb.Bytes()))
	bombReq.Header.Set("Content-Encoding", "gzip")
	if _, err := ReadHTTPRequestBody(bombReq, 4096); !errors.Is(err, ErrRequestBodyTooLarge) {
		t.Fatalf("expected ErrRequestBodyTooLarge, got %v", err)
	}
}

func TestHeaderSupportsGzipRequestEncodingAndOriginKey(t *testing.T) {
	if HeaderSupportsGzipRequestEncoding(nil) {
		t.Fatal("nil header should not support gzip")
	}
	h := http.Header{}
	if HeaderSupportsGzipRequestEncoding(h) {
		t.Fatal("empty header should not support gzip")
	}
	h.Set(RequestEncodingHeader, "identity, GZIP")
	if !HeaderSupportsGzipRequestEncoding(h) {
		t.Fatal("expected gzip support to be detected")
	}

	if got := TransportOriginKey("HTTPS://Hub.Example.COM:8443/api/llm/v1/responses?x=1"); got != "https://hub.example.com:8443" {
		t.Fatalf("TransportOriginKey = %q", got)
	}
	if got := TransportOriginKey("not-a-url"); got != "" {
		t.Fatalf("invalid URL origin = %q, want empty", got)
	}
}
