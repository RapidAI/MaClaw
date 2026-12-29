package httpgzip

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAcceptsGzip(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"identity", false},
		{"br, deflate", false},
		{"gzip", true},
		{"GZIP", true},
		{"x-gzip", true},
		{"br, gzip, deflate", true},
		{"gzip;q=0", false},
		{"gzip;q=0.0", false},
		{"gzip;q=0.5", true},
		{"br, gzip;q=0, *;q=1", false},
		{"*", true},
		{"*;q=0", false},
		{"*;q=0, *;q=0.5", true},
		{"*;q=0.5, *;q=0", true},
		{"gzip;q=NaN, *;q=1", true},
		{"gzip;q=Inf", false},
		{"deflate, *;q=0.8", true},
	}
	for _, tc := range cases {
		if got := AcceptsGzip(tc.header); got != tc.want {
			t.Errorf("AcceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestIsCompressibleContentType(t *testing.T) {
	cases := []struct {
		ct   string
		want bool
	}{
		{"application/json", true},
		{"application/json; charset=utf-8", true},
		{"application/problem+json", true},
		{"application/vnd.api+json", true},
		{"text/plain; charset=utf-8", true},
		{"text/html", true},
		{"text/css", true},
		{"text/javascript", true},
		{"application/javascript", true},
		{"application/xml", true},
		{"application/wasm", true},
		{"image/svg+xml", true},
		{"text/event-stream", false},
		{"text/event-stream; charset=utf-8", false},
		{"image/png", false},
		{"image/jpeg", false},
		{"video/mp4", false},
		{"application/zip", false},
		{"application/gzip", false},
		{"application/octet-stream", false},
		{"application/pdf", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsCompressibleContentType(tc.ct); got != tc.want {
			t.Errorf("IsCompressibleContentType(%q) = %v, want %v", tc.ct, got, tc.want)
		}
	}
}

func TestMiddlewareCompressesLargeJSON(t *testing.T) {
	payload := `{"items":[` + strings.Repeat(`"maclaw-bandwidth-optimization",`, 120) + `"end"]}`
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/data", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if !strings.Contains(strings.ToLower(rr.Header().Get("Vary")), "accept-encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", rr.Header().Get("Vary"))
	}
	if rr.Body.Len() >= len(payload) {
		t.Fatalf("expected compressed body smaller than raw: compressed=%d raw=%d", rr.Body.Len(), len(payload))
	}
	zr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read decoded: %v", err)
	}
	if string(decoded) != payload {
		t.Fatalf("decoded payload mismatch: got %d bytes, want %d bytes", len(decoded), len(payload))
	}
}

func TestMiddlewareKeepsUncompressedWhenNotRequestedOrDisabled(t *testing.T) {
	payload := strings.Repeat(`{"hello":"world"}`, 150)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	for _, ae := range []string{"", "identity", "gzip;q=0", "deflate"} {
		req := httptest.NewRequest(http.MethodGet, "/api/data", nil)
		if ae != "" {
			req.Header.Set("Accept-Encoding", ae)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if got := rr.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("Accept-Encoding=%q: Content-Encoding = %q, want empty", ae, got)
		}
		if rr.Body.String() != payload {
			t.Errorf("Accept-Encoding=%q: body mismatch", ae)
		}
	}
}

func TestMiddlewareSkipsSmallPayloads(t *testing.T) {
	payload := `{"status":"ok"}`
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if got := rr.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q, want empty for tiny payload", got)
	}
	if rr.Body.String() != payload {
		t.Fatalf("body = %q, want %q", rr.Body.String(), payload)
	}
}

func TestMiddlewareDoesNotDoubleCompress(t *testing.T) {
	var raw bytes.Buffer
	zw := gzip.NewWriter(&raw)
	_, _ = zw.Write([]byte(strings.Repeat("already-compressed-", 200)))
	_ = zw.Close()

	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(raw.Bytes())
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if !bytes.Equal(rr.Body.Bytes(), raw.Bytes()) {
		t.Fatalf("pre-compressed body was modified")
	}
}

func TestMiddlewareSkipsSSEAndEarlyFlush(t *testing.T) {
	largeChunk := strings.Repeat("data: token\n\n", 150)

	// Case 1: explicit text/event-stream content type
	hSSE := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(largeChunk))
	}))
	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	hSSE.ServeHTTP(rr, req)
	if got := rr.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("SSE Content-Encoding = %q, want empty", got)
	}

	// Case 2: early Flush before MinBytes commits uncompressed streaming
	hFlush := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"chunk":1}`))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte(largeChunk))
	}))
	req2 := httptest.NewRequest(http.MethodGet, "/stream", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	rr2 := httptest.NewRecorder()
	hFlush.ServeHTTP(rr2, req2)
	if got := rr2.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("early-flush Content-Encoding = %q, want empty", got)
	}
	if !strings.HasPrefix(rr2.Body.String(), `{"chunk":1}`) {
		t.Fatalf("early-flush body corrupted")
	}
}

func TestMiddlewareSkipsBinaryRangeHeadAndUpgrade(t *testing.T) {
	large := strings.Repeat("a", 4096)

	// Binary
	hBin := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte(large))
	}))
	req := httptest.NewRequest(http.MethodGet, "/blob", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	hBin.ServeHTTP(rr, req)
	if rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("binary response should not be gzipped")
	}

	// Range
	hText := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(large))
	}))
	reqRange := httptest.NewRequest(http.MethodGet, "/file.txt", nil)
	reqRange.Header.Set("Accept-Encoding", "gzip")
	reqRange.Header.Set("Range", "bytes=0-100")
	rrRange := httptest.NewRecorder()
	hText.ServeHTTP(rrRange, reqRange)
	if rrRange.Header().Get("Content-Encoding") != "" {
		t.Fatalf("range response should not be gzipped")
	}

	// WebSocket Upgrade
	reqWS := httptest.NewRequest(http.MethodGet, "/ws", nil)
	reqWS.Header.Set("Accept-Encoding", "gzip")
	reqWS.Header.Set("Connection", "Upgrade")
	reqWS.Header.Set("Upgrade", "websocket")
	rrWS := httptest.NewRecorder()
	hText.ServeHTTP(rrWS, reqWS)
	if rrWS.Header().Get("Content-Encoding") != "" {
		t.Fatalf("upgrade response should not be gzipped")
	}

	// HEAD
	reqHead := httptest.NewRequest(http.MethodHead, "/file.txt", nil)
	reqHead.Header.Set("Accept-Encoding", "gzip")
	rrHead := httptest.NewRecorder()
	hText.ServeHTTP(rrHead, reqHead)
	if rrHead.Header().Get("Content-Encoding") != "" {
		t.Fatalf("HEAD response should not be gzipped")
	}
}

func TestMiddlewareSniffsContentTypeWhenUnset(t *testing.T) {
	html := "<!doctype html><html><body>" + strings.Repeat("<p>MaClaw</p>", 120) + "</body></html>"
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(html))
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("Content-Type = %q, want text/html prefix", rr.Header().Get("Content-Type"))
	}
}

func TestMiddlewareUnwrapSupportsResponseController(t *testing.T) {
	var unwrapped http.ResponseWriter
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			t.Fatalf("expected Unwrap() on wrapped ResponseWriter")
		}
		unwrapped = u.Unwrap()
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if unwrapped != rr {
		t.Fatalf("Unwrap() did not return underlying ResponseWriter")
	}
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
}

func TestMiddlewareVaryHeaderNotDuplicated(t *testing.T) {
	payload := strings.Repeat(`{"k":"v"}`, 200)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Vary", "Accept-Encoding")
		_, _ = w.Write([]byte(payload))
	}))
	req := httptest.NewRequest(http.MethodGet, "/api", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	varyCount := 0
	for _, v := range rr.Header().Values("Vary") {
		if strings.EqualFold(strings.TrimSpace(v), "Accept-Encoding") {
			varyCount++
		}
	}
	if varyCount != 1 {
		t.Fatalf("Vary headers = %v, want single Accept-Encoding", rr.Header().Values("Vary"))
	}
}

func TestMiddlewareSetsVaryForUncompressedCompressibleResponses(t *testing.T) {
	payload := strings.Repeat(`{"hello":"world"}`, 150)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	// No Accept-Encoding: stays uncompressed, still emits Vary: Accept-Encoding.
	req := httptest.NewRequest(http.MethodGet, "/api/data", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q, want empty", rr.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(strings.ToLower(rr.Header().Get("Vary")), "accept-encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", rr.Header().Get("Vary"))
	}

	// Binary response without Accept-Encoding must not emit Vary: Accept-Encoding.
	hBin := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte(payload))
	}))
	reqBin := httptest.NewRequest(http.MethodGet, "/blob", nil)
	rrBin := httptest.NewRecorder()
	hBin.ServeHTTP(rrBin, reqBin)
	if strings.Contains(strings.ToLower(rrBin.Header().Get("Vary")), "accept-encoding") {
		t.Fatalf("binary Vary = %q, want no Accept-Encoding", rrBin.Header().Get("Vary"))
	}

	// 204 without Accept-Encoding must not emit Vary: Accept-Encoding.
	h204 := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNoContent)
	}))
	req204 := httptest.NewRequest(http.MethodGet, "/empty", nil)
	rr204 := httptest.NewRecorder()
	h204.ServeHTTP(rr204, req204)
	if strings.Contains(strings.ToLower(rr204.Header().Get("Vary")), "accept-encoding") {
		t.Fatalf("204 Vary = %q, want no Accept-Encoding", rr204.Header().Get("Vary"))
	}
}

func TestMiddlewareLargeUnsizedSingleWriteUsesDefaultTier(t *testing.T) {
	payload := strings.Repeat(`{"entry":"maclaw-service-payload","ok":true},`, 2000)
	if len(payload) < DefaultLargeBytes {
		t.Fatalf("test payload too small: %d", len(payload))
	}
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/big", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rr.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read decoded: %v", err)
	}
	if string(decoded) != payload {
		t.Fatalf("decoded mismatch: got %d, want %d", len(decoded), len(payload))
	}
}

func TestMiddlewarePoolReuseSafety(t *testing.T) {
	large := strings.Repeat(`{"k":"value"}`, 200)
	small := `{"ok":true}`
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(large))
		case "/small":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(small))
		case "/nocontent":
			w.WriteHeader(http.StatusNoContent)
		}
	}))

	for range 5 {
		// 1. Large gzipped
		r1 := httptest.NewRequest(http.MethodGet, "/large", nil)
		r1.Header.Set("Accept-Encoding", "gzip")
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r1)
		if w1.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("/large Content-Encoding = %q, want gzip", w1.Header().Get("Content-Encoding"))
		}
		// 2. Small uncompressed
		r2 := httptest.NewRequest(http.MethodGet, "/small", nil)
		r2.Header.Set("Accept-Encoding", "gzip")
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		if w2.Header().Get("Content-Encoding") != "" || w2.Body.String() != small {
			t.Fatalf("/small got encoding=%q body=%q", w2.Header().Get("Content-Encoding"), w2.Body.String())
		}
		// 3. 204
		r3 := httptest.NewRequest(http.MethodGet, "/nocontent", nil)
		r3.Header.Set("Accept-Encoding", "gzip")
		w3 := httptest.NewRecorder()
		h.ServeHTTP(w3, r3)
		if w3.Code != http.StatusNoContent || w3.Body.Len() != 0 {
			t.Fatalf("/nocontent got code=%d len=%d", w3.Code, w3.Body.Len())
		}
		// 4. Large uncompressed
		r4 := httptest.NewRequest(http.MethodGet, "/large", nil)
		r4.Header.Set("Accept-Encoding", "identity")
		w4 := httptest.NewRecorder()
		h.ServeHTTP(w4, r4)
		if w4.Header().Get("Content-Encoding") != "" || w4.Body.String() != large {
			t.Fatalf("/large identity got encoding=%q len=%d", w4.Header().Get("Content-Encoding"), w4.Body.Len())
		}
	}
}

type failingWriter struct {
	header http.Header
	err    error
}

func (f *failingWriter) Header() http.Header       { return f.header }
func (f *failingWriter) WriteHeader(int)           {}
func (f *failingWriter) Write([]byte) (int, error) { return 0, f.err }

func TestMiddlewarePropagatesCommitPassThroughError(t *testing.T) {
	wantErr := io.ErrClosedPipe
	fw := &failingWriter{header: make(http.Header), err: wantErr}
	var gotErr error
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"part":1}`))
		// Now set Content-Encoding to force commitPassThrough on next Write.
		w.Header().Set("Content-Encoding", "br")
		_, gotErr = w.Write([]byte(`{"part":2}`))
	}))
	req := httptest.NewRequest(http.MethodGet, "/fail", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(fw, req)
	if gotErr != wantErr {
		t.Fatalf("gotErr = %v, want %v", gotErr, wantErr)
	}
}

func TestVaryResponseWriterUnwrap(t *testing.T) {
	var unwrapped http.ResponseWriter
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			t.Fatalf("expected Unwrap() on varyResponseWriter")
		}
		unwrapped = u.Unwrap()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	req := httptest.NewRequest(http.MethodGet, "/plain", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if unwrapped != rr {
		t.Fatalf("Unwrap() did not return underlying ResponseWriter")
	}
}

func TestMiddlewareFlushAfterGzip(t *testing.T) {
	chunk1 := strings.Repeat("alpha-chunk-", 120)
	chunk2 := strings.Repeat("beta-chunk-", 120)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(chunk1))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte(chunk2))
	}))
	req := httptest.NewRequest(http.MethodGet, "/flush-after", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rr.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read decoded: %v", err)
	}
	if string(decoded) != chunk1+chunk2 {
		t.Fatalf("decoded mismatch: got %d, want %d", len(decoded), len(chunk1)+len(chunk2))
	}
}

func TestMiddlewareMultiLineAcceptEncoding(t *testing.T) {
	payload := strings.Repeat(`{"multi":"line"},`, 150)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/multi", nil)
	req.Header.Add("Accept-Encoding", "deflate")
	req.Header.Add("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if got := rr.Header().Get("Content-Encoding"); got != EncodingGzip {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/multi", nil)
	req2.Header.Add("Accept-Encoding", "br")
	req2.Header.Add("Accept-Encoding", "zstd")
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)

	if got := rr2.Header().Get("Content-Encoding"); got != EncodingZstd {
		t.Fatalf("Content-Encoding = %q, want zstd", got)
	}
}

func TestMiddlewareVarySniffsUnsetContentType(t *testing.T) {
	html := "<!doctype html><html><body>" + strings.Repeat("<p>MaClaw</p>", 100) + "</body></html>"
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(html))
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q, want empty", rr.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(strings.ToLower(rr.Header().Get("Vary")), "accept-encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", rr.Header().Get("Vary"))
	}
}

func BenchmarkAcceptsGzip(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if !AcceptsGzip("br, deflate, gzip;q=0.9, identity;q=0.5") {
			b.Fatal("expected true")
		}
	}
}

func TestMiddlewareSkipsMultiLineEventStreamAccept(t *testing.T) {
	payload := strings.Repeat("data: chunk\n\n", 150)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Add("Accept", "application/json")
	req.Header.Add("Accept", "TEXT/EVENT-STREAM")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if got := rr.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q, want empty for multi-line SSE Accept", got)
	}
}
