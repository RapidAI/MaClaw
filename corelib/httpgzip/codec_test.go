package httpgzip

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

func TestNegotiateEncoding(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"identity", ""},
		{"zstd, br, gzip", EncodingZstd},
		{"gzip, br, zstd", EncodingZstd},
		{"br, gzip", EncodingBr},
		{"gzip, deflate", EncodingGzip},
		{"x-gzip", EncodingGzip},
		{"zstd;q=0, br, gzip", EncodingBr},
		{"zstd;q=0, br;q=0, gzip", EncodingGzip},
		{"zstd;q=0, br;q=0, gzip;q=0, *;q=1", ""},
		{"*", EncodingZstd},
		{"zstd;q=0, *;q=0.8", EncodingBr},
		{"zstd;q=0, br;q=0, *;q=0.8", EncodingGzip},
		{"gzip;q=0.5, br;q=0.5", EncodingBr},
	}
	for _, tc := range cases {
		if got := NegotiateEncoding(tc.header); got != tc.want {
			t.Errorf("NegotiateEncoding(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestMiddlewareAndWrapTransportRoundTrip(t *testing.T) {
	payload := strings.Repeat(`{"id":42,"name":"maclaw","status":"running","tags":["hub","gzip","zstd"]},`, 80)
	srv := httptest.NewServer(Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(payload))
	})))
	defer srv.Close()

	// 1. Wrapped client negotiates zstd by default and transparently decodes.
	var seenAE string
	var seenCE string
	base := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		seenAE = req.Header.Get("Accept-Encoding")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if resp != nil {
			seenCE = resp.Header.Get("Content-Encoding")
		}
		return resp, err
	})
	client := &http.Client{Transport: WrapTransport(base)}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if seenAE != DefaultClientAcceptEncoding {
		t.Fatalf("Accept-Encoding = %q, want %q", seenAE, DefaultClientAcceptEncoding)
	}
	if seenCE != EncodingZstd {
		t.Fatalf("wire Content-Encoding = %q, want %q", seenCE, EncodingZstd)
	}
	if !resp.Uncompressed || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("expected decompressed response metadata, got Uncompressed=%v CE=%q", resp.Uncompressed, resp.Header.Get("Content-Encoding"))
	}
	if string(body) != payload {
		t.Fatalf("decoded payload mismatch: got %d, want %d", len(body), len(payload))
	}

	// 2. Explicit Accept-Encoding: identity stays uncompressed.
	reqID, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	reqID.Header.Set("Accept-Encoding", "identity")
	respID, err := client.Do(reqID)
	if err != nil {
		t.Fatalf("GET identity: %v", err)
	}
	bodyID, _ := io.ReadAll(respID.Body)
	_ = respID.Body.Close()
	if seenCE != "" {
		t.Fatalf("identity wire Content-Encoding = %q, want empty", seenCE)
	}
	if string(bodyID) != payload {
		t.Fatalf("identity payload mismatch")
	}

	// 3. Explicit br and gzip negotiation round-trip.
	for _, enc := range []string{EncodingBr, EncodingGzip} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		req.Header.Set("Accept-Encoding", enc)
		rawResp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("GET %s: %v", enc, err)
		}
		if got := rawResp.Header.Get("Content-Encoding"); got != enc {
			_ = rawResp.Body.Close()
			t.Fatalf("GET %s: wire Content-Encoding = %q, want %q", enc, got, enc)
		}
		decResp, err := DecompressResponse(rawResp)
		if err != nil {
			_ = rawResp.Body.Close()
			t.Fatalf("DecompressResponse %s: %v", enc, err)
		}
		decoded, err := io.ReadAll(decResp.Body)
		_ = decResp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", enc, err)
		}
		if string(decoded) != payload {
			t.Fatalf("%s decoded mismatch: got %d, want %d", enc, len(decoded), len(payload))
		}
	}
}

func TestServeFilePrecompressed(t *testing.T) {
	dir := t.TempDir()
	origPath := filepath.Join(dir, "app.js")
	origData := []byte(strings.Repeat("console.log('maclaw-precompressed');\n", 80))
	if err := os.WriteFile(origPath, origData, 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	_ = os.Chtimes(origPath, future.Add(-time.Minute), future.Add(-time.Minute))

	// Write fresh .br and .gz sidecars.
	var brBuf bytes.Buffer
	bw := brotli.NewWriterLevel(&brBuf, 11)
	_, _ = bw.Write(origData)
	_ = bw.Close()
	brPath := origPath + ".br"
	if err := os.WriteFile(brPath, brBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(brPath, future, future)

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(origData)
	_ = gw.Close()
	gzPath := origPath + ".gz"
	if err := os.WriteFile(gzPath, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(gzPath, future, future)

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ServeFile(w, r, origPath)
	})

	// Request preferring br/zstd gets pre-compressed .br.
	reqBr := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	reqBr.Header.Set("Accept-Encoding", "zstd, br, gzip")
	rrBr := httptest.NewRecorder()
	h.ServeHTTP(rrBr, reqBr)
	if got := rrBr.Header().Get("Content-Encoding"); got != EncodingBr {
		t.Fatalf("Content-Encoding = %q, want br", got)
	}
	if !bytes.Equal(rrBr.Body.Bytes(), brBuf.Bytes()) {
		t.Fatalf("expected exact pre-compressed .br bytes")
	}

	// Stale .br sidecar is skipped in favor of fresh .gz.
	stale := future.Add(-2 * time.Minute)
	_ = os.Chtimes(brPath, stale, stale)
	rrGz := httptest.NewRecorder()
	h.ServeHTTP(rrGz, reqBr)
	if got := rrGz.Header().Get("Content-Encoding"); got != EncodingGzip {
		t.Fatalf("with stale .br, Content-Encoding = %q, want gzip", got)
	}
	if !bytes.Equal(rrGz.Body.Bytes(), gzBuf.Bytes()) {
		t.Fatalf("expected exact pre-compressed .gz bytes")
	}

	// No Accept-Encoding serves uncompressed original.
	reqPlain := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	rrPlain := httptest.NewRecorder()
	h.ServeHTTP(rrPlain, reqPlain)
	if got := rrPlain.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("plain Content-Encoding = %q, want empty", got)
	}
	if !bytes.Equal(rrPlain.Body.Bytes(), origData) {
		t.Fatalf("plain body mismatch")
	}
}

func TestDictCodecRoundTripAndLimit(t *testing.T) {
	dict := []byte(`{"task_id":"","status":"running","tenant_id":"default","machine_id":"mac-","updated_at":"2026-12-28T00:00:00Z","payload":{"ok":true,"message":""}}`)
	codec, err := NewDictCodec(dict, zstd.SpeedBetterCompression)
	if err != nil {
		t.Fatalf("NewDictCodec: %v", err)
	}
	src := []byte(`{"task_id":"task-12345","status":"running","tenant_id":"default","machine_id":"mac-01","updated_at":"2026-12-28T13:30:00Z","payload":{"ok":true,"message":"sync completed"}}`)
	enc, err := codec.Encode(src)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(enc) >= len(src) {
		t.Fatalf("expected dict-compressed payload smaller than raw: enc=%d raw=%d", len(enc), len(src))
	}
	dec, err := codec.Decode(enc, 4096)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if !bytes.Equal(dec, src) {
		t.Fatalf("decoded mismatch: got %q, want %q", dec, src)
	}
	if _, err := codec.Decode(enc, 16); err != ErrDecompressedTooLarge {
		t.Fatalf("expected ErrDecompressedTooLarge, got %v", err)
	}
}

func TestCompressAndDecompressPayload(t *testing.T) {
	raw := []byte(strings.Repeat(`{"key":"value","count":123,"enabled":true},`, 40))
	for _, enc := range []string{EncodingZstd, EncodingBr, EncodingGzip} {
		wire, gotEnc := CompressPayloadIfWorthwhile(raw, enc, DefaultMinBytes)
		if gotEnc != enc || len(wire) >= len(raw) {
			t.Fatalf("%s: gotEnc=%q wire=%d raw=%d", enc, gotEnc, len(wire), len(raw))
		}
		decoded, err := DecompressPayloadWithLimit(wire, gotEnc, int64(len(raw)+10))
		if err != nil {
			t.Fatalf("%s decode: %v", enc, err)
		}
		if !bytes.Equal(decoded, raw) {
			t.Fatalf("%s round-trip mismatch", enc)
		}
		if _, err := DecompressPayloadWithLimit(wire, gotEnc, 16); err != ErrDecompressedTooLarge {
			t.Fatalf("%s expected ErrDecompressedTooLarge, got %v", enc, err)
		}
	}

	// Case-insensitive / padded encoding names are normalized cleanly.
	wireUpper, encUpper := CompressPayloadIfWorthwhile(raw, " ZSTD ", DefaultMinBytes)
	if encUpper != EncodingZstd {
		t.Fatalf("expected normalized encoding zstd, got %q", encUpper)
	}
	if dec, err := DecompressPayloadWithLimit(wireUpper, " Zstd ", int64(len(raw)+10)); err != nil || !bytes.Equal(dec, raw) {
		t.Fatalf("case-insensitive zstd decode failed: err=%v len=%d", err, len(dec))
	}

	// Small payload stays uncompressed.
	tiny := []byte(`{"ok":true}`)
	wire, gotEnc := CompressPayloadIfWorthwhile(tiny, EncodingZstd, DefaultMinBytes)
	if gotEnc != "" || !bytes.Equal(wire, tiny) {
		t.Fatalf("tiny payload should not be compressed: gotEnc=%q", gotEnc)
	}
}

func TestCompressionRatioSummary(t *testing.T) {
	sample := []byte(`{"items":[` + strings.Repeat(`{"id":"tsk_123456","tenant_id":"default","status":"running","title":"Sync workspace state","progress":75,"updated_at":"2026-12-28T13:30:00Z"},`, 100) + `{"end":true}]}`)

	var gz1 bytes.Buffer
	w1, _ := gzip.NewWriterLevel(&gz1, gzip.BestSpeed)
	_, _ = w1.Write(sample)
	_ = w1.Close()

	var gz6 bytes.Buffer
	w6, _ := gzip.NewWriterLevel(&gz6, 6)
	_, _ = w6.Write(sample)
	_ = w6.Close()

	var br5 bytes.Buffer
	wb5 := brotli.NewWriterLevel(&br5, 5)
	_, _ = wb5.Write(sample)
	_ = wb5.Close()

	zDefault, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	zd := zDefault.EncodeAll(sample, nil)
	_ = zDefault.Close()

	zBetter, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression), zstd.WithEncoderConcurrency(1))
	zb := zBetter.EncodeAll(sample, nil)
	_ = zBetter.Close()

	t.Logf("raw=%d gzip1=%d (%.1f%%) gzip6=%d (%.1f%%) br5=%d (%.1f%%) zstd_default=%d (%.1f%%) zstd_better=%d (%.1f%%)",
		len(sample),
		gz1.Len(), 100*float64(gz1.Len())/float64(len(sample)),
		gz6.Len(), 100*float64(gz6.Len())/float64(len(sample)),
		br5.Len(), 100*float64(br5.Len())/float64(len(sample)),
		len(zd), 100*float64(len(zd))/float64(len(sample)),
		len(zb), 100*float64(len(zb))/float64(len(sample)),
	)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
