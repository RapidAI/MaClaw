package httpgzip

import (
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	kgzip "github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// DefaultClientAcceptEncoding is advertised by MaClaw Go clients so official
// services negotiate the highest-ratio encoding supported by both sides.
const DefaultClientAcceptEncoding = "zstd, br, gzip"

var (
	zstdDecoderPool = sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
			if err != nil {
				return nil
			}
			return dec
		},
	}
	gzipReaderPool = sync.Pool{
		New: func() any {
			return &kgzip.Reader{}
		},
	}
)

// WrapTransport wraps base so outbound requests without an explicit
// Accept-Encoding header advertise zstd, br, gzip and responses encoded with
// any of those codings are transparently decompressed.
//
// Callers that explicitly set Accept-Encoding (e.g. "identity" for raw binary
// downloads), as well as HEAD, Range, Upgrade, and SSE requests, are left
// untouched.
func WrapTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if _, already := base.(*compressTransport); already {
		return base
	}
	return &compressTransport{base: base}
}

type compressTransport struct {
	base http.RoundTripper
}

func (t *compressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || shouldSkipClientRequest(req) || len(req.Header.Values("Accept-Encoding")) > 0 {
		return t.base.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Accept-Encoding", DefaultClientAcceptEncoding)
	resp, err := t.base.RoundTrip(clone)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	decResp, decErr := DecompressResponse(resp)
	if decErr != nil {
		_ = resp.Body.Close()
		return nil, decErr
	}
	return decResp, nil
}

// CloseIdleConnections forwards idle connection cleanup to the wrapped
// RoundTripper so http.Client.CloseIdleConnections continues to work.
func (t *compressTransport) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// Base returns the underlying *http.Transport when the wrapped RoundTripper is
// an *http.Transport or exposes Base() *http.Transport (such as hubTransport).
func (t *compressTransport) Base() *http.Transport {
	if tr, ok := t.base.(*http.Transport); ok {
		return tr
	}
	if b, ok := t.base.(interface{ Base() *http.Transport }); ok {
		return b.Base()
	}
	return nil
}

func shouldSkipClientRequest(req *http.Request) bool {
	if req.Method == http.MethodHead {
		return true
	}
	if req.Header.Get("Range") != "" {
		return true
	}
	if req.Header.Get("Upgrade") != "" || headerHasToken(req.Header.Get("Connection"), "upgrade") {
		return true
	}
	if acceptsEventStream(req) {
		return true
	}
	return false
}

// DecompressResponse wraps resp.Body with a streaming decoder when
// Content-Encoding is zstd, br, or gzip. Uncompressed or unknown encodings are
// returned untouched.
func DecompressResponse(resp *http.Response) (*http.Response, error) {
	if resp == nil || resp.Body == nil {
		return resp, nil
	}
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if enc == "" || enc == "identity" {
		return resp, nil
	}
	switch enc {
	case EncodingZstd:
		dec := getZstdDecoder()
		if dec != nil {
			if err := dec.Reset(resp.Body); err == nil {
				resp.Body = &pooledZstdReadCloser{orig: resp.Body, dec: dec}
				markDecompressed(resp)
				return resp, nil
			}
			putZstdDecoder(dec)
		}
		dec, err := zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return resp, err
		}
		resp.Body = &pooledZstdReadCloser{orig: resp.Body, dec: dec}
		markDecompressed(resp)
		return resp, nil
	case EncodingBr:
		resp.Body = &wrapReadCloser{
			Reader: brotli.NewReader(resp.Body),
			closer: resp.Body,
		}
		markDecompressed(resp)
		return resp, nil
	case EncodingGzip, "x-gzip":
		zr := gzipReaderPool.Get().(*kgzip.Reader)
		if err := zr.Reset(resp.Body); err != nil {
			gzipReaderPool.Put(zr)
			return resp, err
		}
		resp.Body = &pooledGzipReadCloser{orig: resp.Body, zr: zr}
		markDecompressed(resp)
		return resp, nil
	default:
		return resp, nil
	}
}

func markDecompressed(resp *http.Response) {
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
}

func getZstdDecoder() *zstd.Decoder {
	v := zstdDecoderPool.Get()
	if v == nil {
		return nil
	}
	dec, _ := v.(*zstd.Decoder)
	return dec
}

func putZstdDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	_ = dec.Reset(nil)
	zstdDecoderPool.Put(dec)
}

type pooledZstdReadCloser struct {
	orig   io.ReadCloser
	dec    *zstd.Decoder
	closed bool
}

func (r *pooledZstdReadCloser) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	return r.dec.Read(p)
}

func (r *pooledZstdReadCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	origErr := r.orig.Close()
	putZstdDecoder(r.dec)
	r.dec = nil
	r.orig = nil
	return origErr
}

type pooledGzipReadCloser struct {
	orig   io.ReadCloser
	zr     *kgzip.Reader
	closed bool
}

func (r *pooledGzipReadCloser) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	return r.zr.Read(p)
}

func (r *pooledGzipReadCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	zErr := r.zr.Close()
	gzipReaderPool.Put(r.zr)
	r.zr = nil
	origErr := r.orig.Close()
	r.orig = nil
	if origErr != nil {
		return origErr
	}
	return zErr
}

type wrapReadCloser struct {
	io.Reader
	closer io.Closer
}

func (w *wrapReadCloser) Close() error {
	return w.closer.Close()
}
