package llmpool

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const (
	// RequestEncodingHeader is advertised on responses by Hub and HubCenter to
	// signal that their LLM ingress endpoints accept Content-Encoding: gzip on
	// JSON request bodies.
	RequestEncodingHeader = "X-MaClaw-Request-Encoding"

	// QuoteBodyReuseHeader is advertised by HubCenter on /api/llm/v1/quotes
	// responses when the quoted request body is retained in memory for the
	// paired /api/llm/v1/chat/completions call, and sent by Hub on that paired
	// call when omitting the duplicate request body.
	QuoteBodyReuseHeader = "X-MaClaw-Quote-Body-Reuse"

	// QuoteBodyRequiredHeader is returned by HubCenter (with HTTP 412) when a
	// quote matched but its cached body was evicted under memory pressure,
	// instructing Hub to resend the same quote with the full request body.
	QuoteBodyRequiredHeader = "X-MaClaw-Quote-Body-Required"

	// RequestDigestHeader carries the lowercase hex SHA-256 digest of the
	// uncompressed JSON request body when QuoteBodyReuseHeader is used.
	RequestDigestHeader = "X-MaClaw-Request-Digest"

	requestGzipMinBytes = 1024
)

var (
	// ErrRequestBodyTooLarge indicates a decompressed request body exceeded maxBytes.
	ErrRequestBodyTooLarge = errors.New("request body exceeds maximum allowed size")
	// ErrUnsupportedContentEncoding indicates a Content-Encoding other than gzip/identity.
	ErrUnsupportedContentEncoding = errors.New("unsupported content encoding")
)

var requestGzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

var requestGzipReaderPool sync.Pool

// CompressRequestBodyGzip compresses JSON request bodies >= 1 KiB using
// gzip.BestSpeed. It returns (compressed, true) only when compression shrinks
// the payload; otherwise it returns (body, false).
func CompressRequestBodyGzip(body []byte) ([]byte, bool) {
	if len(body) < requestGzipMinBytes {
		return body, false
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 3)
	gz := requestGzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, werr := gz.Write(body)
	cerr := gz.Close()
	gz.Reset(io.Discard)
	requestGzipWriterPool.Put(gz)
	if werr != nil || cerr != nil || buf.Len() >= len(body) {
		return body, false
	}
	return buf.Bytes(), true
}

// ReadHTTPRequestBody reads an HTTP request body up to maxBytes, transparently
// decompressing Content-Encoding: gzip payloads with strict decompressed size
// bounding to prevent zip-bomb expansion.
func ReadHTTPRequestBody(r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	if maxBytes <= 0 {
		maxBytes = 10 << 20
	}
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch enc {
	case "", "identity":
		data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, ErrRequestBodyTooLarge
		}
		return data, nil
	case "gzip":
		limitedWire := &io.LimitedReader{R: r.Body, N: maxBytes}
		var zr *gzip.Reader
		var err error
		if pooled := requestGzipReaderPool.Get(); pooled != nil {
			zr = pooled.(*gzip.Reader)
			err = zr.Reset(limitedWire)
		} else {
			zr, err = gzip.NewReader(limitedWire)
		}
		if err != nil {
			limitedWire.R = nil
			if zr != nil {
				requestGzipReaderPool.Put(zr)
			}
			return nil, fmt.Errorf("invalid gzip request body: %w", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(zr, maxBytes+1))
		closeErr := zr.Close()
		limitedWire.R = nil
		requestGzipReaderPool.Put(zr)
		if readErr != nil {
			return nil, fmt.Errorf("decompress gzip request body: %w", readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("finish gzip request body: %w", closeErr)
		}
		if int64(len(data)) > maxBytes {
			return nil, ErrRequestBodyTooLarge
		}
		return data, nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedContentEncoding, enc)
	}
}

// HeaderSupportsGzipRequestEncoding reports whether response headers advertise
// support for gzip-compressed request bodies.
func HeaderSupportsGzipRequestEncoding(h http.Header) bool {
	if h == nil {
		return false
	}
	for _, val := range h.Values(RequestEncodingHeader) {
		for _, part := range strings.Split(val, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "gzip") {
				return true
			}
		}
	}
	return false
}

// TransportOriginKey normalizes rawURL to "scheme://host" (lowercase) for
// per-origin transport capability tracking.
func TransportOriginKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
