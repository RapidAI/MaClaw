package httpgzip

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	kgzip "github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

const (
	// DefaultMinBytes keeps tiny responses (health checks, short acks) off the
	// compression path because header overhead and CPU exceed bandwidth savings.
	// Lowered to 512 bytes to maximize bandwidth savings on compact JSON APIs.
	DefaultMinBytes = 512

	// DefaultLargeBytes switches encoders from their fast tier to their
	// higher-ratio tier when the response size hint exceeds this threshold.
	DefaultLargeBytes = 64 << 10

	// maxPooledBufCap prevents a custom high-MinBytes request from pinning a
	// large buffer in responseWriterPool indefinitely.
	maxPooledBufCap = 8 << 10

	// Encoding names used in Content-Encoding / Accept-Encoding negotiation.
	EncodingZstd = "zstd"
	EncodingBr   = "br"
	EncodingGzip = "gzip"
)

// Options configures the HTTP response compression middleware.
type Options struct {
	// MinBytes is the minimum response body size before compression engages.
	// Responses smaller than MinBytes are sent uncompressed.
	// Defaults to DefaultMinBytes when <= 0.
	MinBytes int

	// LargeBytes is the response size hint threshold (max of declared
	// Content-Length and bytes buffered when compression engages) above which
	// the middleware selects the higher-ratio encoder tier.
	// Defaults to DefaultLargeBytes when <= 0.
	LargeBytes int

	// SkipFunc, when non-nil and returning true, bypasses compression handling
	// completely for the request.
	SkipFunc func(r *http.Request) bool
}

// DefaultOptions returns the standard bandwidth-first compression options
// used by MaClaw official services.
func DefaultOptions() Options {
	return Options{
		MinBytes:   DefaultMinBytes,
		LargeBytes: DefaultLargeBytes,
	}
}

type compressingWriter interface {
	io.WriteCloser
	Flush() error
	Reset(io.Writer)
}

var (
	zstdFastWriterPool = sync.Pool{
		New: func() any {
			zw, err := zstd.NewWriter(io.Discard,
				zstd.WithEncoderLevel(zstd.SpeedDefault),
				zstd.WithEncoderConcurrency(1),
			)
			if err != nil {
				return nil
			}
			return zw
		},
	}
	zstdBetterWriterPool = sync.Pool{
		New: func() any {
			zw, err := zstd.NewWriter(io.Discard,
				zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
				zstd.WithEncoderConcurrency(1),
			)
			if err != nil {
				return nil
			}
			return zw
		},
	}
	brotliFastWriterPool = sync.Pool{
		New: func() any {
			return brotli.NewWriterLevel(io.Discard, 5)
		},
	}
	brotliBetterWriterPool = sync.Pool{
		New: func() any {
			return brotli.NewWriterLevel(io.Discard, 6)
		},
	}
	gzipWriterPool = sync.Pool{
		New: func() any {
			zw, err := kgzip.NewWriterLevel(io.Discard, 6)
			if err != nil {
				return kgzip.NewWriter(io.Discard)
			}
			return zw
		},
	}
	responseWriterPool = sync.Pool{
		New: func() any {
			return &gzipResponseWriter{}
		},
	}
)

// Middleware wraps next with transparent HTTP response compression using
// DefaultOptions. Negotiation order is zstd -> br -> gzip -> uncompressed.
// Clients that omit Accept-Encoding or disable these codings receive
// uncompressed responses seamlessly.
func Middleware(next http.Handler) http.Handler {
	return MiddlewareWithOptions(DefaultOptions(), next)
}

// MiddlewareWithOptions wraps next with configurable HTTP response compression.
func MiddlewareWithOptions(opts Options, next http.Handler) http.Handler {
	if next == nil {
		return nil
	}
	if opts.MinBytes <= 0 {
		opts.MinBytes = DefaultMinBytes
	}
	if opts.LargeBytes <= 0 {
		opts.LargeBytes = DefaultLargeBytes
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if shouldSkipRequest(r, opts.SkipFunc) {
			next.ServeHTTP(w, r)
			return
		}
		enc := NegotiateRequestEncoding(r)
		if enc == "" {
			// Still mark compressible responses with Vary: Accept-Encoding so
			// shared caches/CDNs do not serve an uncompressed copy to clients
			// that support zstd/br/gzip.
			next.ServeHTTP(&varyResponseWriter{w: w}, r)
			return
		}
		gw := responseWriterPool.Get().(*gzipResponseWriter)
		gw.w = w
		gw.encoding = enc
		gw.minBytes = opts.MinBytes
		gw.largeBytes = opts.LargeBytes
		gw.state = stateUndecided
		gw.status = 0
		gw.wroteHeader = false
		gw.hijacked = false
		gw.buf = gw.buf[:0]
		gw.cw = nil
		gw.pool = nil
		defer gw.closeAndPut()
		next.ServeHTTP(gw, r)
	})
}

func shouldSkipRequest(r *http.Request, skipFunc func(*http.Request) bool) bool {
	if r == nil {
		return true
	}
	if r.Method == http.MethodHead {
		return true
	}
	if r.Header.Get("Range") != "" {
		return true
	}
	if r.Header.Get("Upgrade") != "" || headerHasToken(r.Header.Get("Connection"), "upgrade") {
		return true
	}
	if acceptsEventStream(r) {
		return true
	}
	if skipFunc != nil && skipFunc(r) {
		return true
	}
	return false
}

// NegotiateRequestEncoding selects the best supported Content-Encoding across
// all Accept-Encoding header lines on r according to RFC 9110 §5.3.
// Preference order (bandwidth-first with moderate CPU): zstd > br > gzip.
// Returns "" when none of them are accepted.
func NegotiateRequestEncoding(r *http.Request) string {
	if r == nil {
		return ""
	}
	vals := r.Header.Values("Accept-Encoding")
	switch len(vals) {
	case 0:
		return ""
	case 1:
		return NegotiateEncoding(vals[0])
	default:
		return negotiateEncodingValues(vals)
	}
}

// NegotiateEncoding selects the best supported Content-Encoding from an
// Accept-Encoding header according to RFC 9110 q-value rules.
// Preference order (bandwidth-first with moderate CPU): zstd > br > gzip.
// Returns "" when none of them are accepted.
func NegotiateEncoding(header string) string {
	if header == "" {
		return ""
	}
	return negotiateEncodingValues([]string{header})
}

// AcceptsGzip reports whether an HTTP Accept-Encoding header value permits
// gzip responses according to RFC 9110 q-value rules.
func AcceptsGzip(header string) bool {
	if header == "" {
		return false
	}
	_, _, gzipQ, _, gzipSeen, _, wildcardQ, wildcardSeen := parseAcceptEncoding([]string{header})
	if gzipSeen {
		return gzipQ > 0
	}
	if wildcardSeen {
		return wildcardQ > 0
	}
	return false
}

func negotiateEncodingValues(headers []string) string {
	zstdQ, brQ, gzipQ, zstdSeen, gzipSeen, brSeen, wildcardQ, wildcardSeen := parseAcceptEncoding(headers)

	effectiveQ := func(seen bool, q float64) float64 {
		if seen {
			return q
		}
		if wildcardSeen {
			return wildcardQ
		}
		return 0
	}

	if effectiveQ(zstdSeen, zstdQ) > 0 {
		return EncodingZstd
	}
	if effectiveQ(brSeen, brQ) > 0 {
		return EncodingBr
	}
	if effectiveQ(gzipSeen, gzipQ) > 0 {
		return EncodingGzip
	}
	return ""
}

func parseAcceptEncoding(headers []string) (
	zstdQ, brQ, gzipQ float64,
	zstdSeen, gzipSeen, brSeen bool,
	wildcardQ float64,
	wildcardSeen bool,
) {
	for _, header := range headers {
		for rest := header; rest != ""; {
			var part string
			part, rest, _ = strings.Cut(rest, ",")
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			codingPart, params, _ := strings.Cut(part, ";")
			coding := strings.TrimSpace(codingPart)
			if coding == "" {
				continue
			}
			q := 1.0
			valid := true
			for params != "" {
				var param string
				param, params, _ = strings.Cut(params, ";")
				param = strings.TrimSpace(param)
				if param == "" {
					continue
				}
				key, val, ok := strings.Cut(param, "=")
				if !ok {
					continue
				}
				key = strings.TrimSpace(key)
				if !strings.EqualFold(key, "q") {
					continue
				}
				parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
				if err != nil || !(parsed >= 0 && parsed <= 1) {
					valid = false
					break
				}
				q = parsed
			}
			if !valid {
				continue
			}
			if strings.EqualFold(coding, "zstd") {
				zstdSeen = true
				if q > zstdQ {
					zstdQ = q
				}
			} else if strings.EqualFold(coding, "br") {
				brSeen = true
				if q > brQ {
					brQ = q
				}
			} else if strings.EqualFold(coding, "gzip") || strings.EqualFold(coding, "x-gzip") {
				gzipSeen = true
				if q > gzipQ {
					gzipQ = q
				}
			} else if coding == "*" {
				wildcardSeen = true
				if q > wildcardQ {
					wildcardQ = q
				}
			}
		}
	}
	return
}

// IsCompressibleContentType reports whether ct is a text-like or structured
// media type suitable for compression. Streaming SSE (text/event-stream)
// and binary/pre-compressed formats return false.
func IsCompressibleContentType(ct string) bool {
	if ct == "" {
		return false
	}
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = ct[:idx]
	}
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false
	}
	mediaType := strings.ToLower(ct)
	if mediaType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json",
		"application/problem+json",
		"application/openapi+json",
		"application/javascript",
		"application/x-javascript",
		"application/ecmascript",
		"application/xml",
		"application/xhtml+xml",
		"application/rss+xml",
		"application/atom+xml",
		"application/wasm",
		"application/x-www-form-urlencoded",
		"application/yaml",
		"application/x-yaml",
		"application/toml",
		"application/csv",
		"image/svg+xml":
		return true
	}
	if strings.HasPrefix(mediaType, "application/") {
		if strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
			return true
		}
	}
	return false
}

type writerState uint8

const (
	stateUndecided writerState = iota
	stateCompressed
	statePassThrough
)

type gzipResponseWriter struct {
	w           http.ResponseWriter
	encoding    string
	minBytes    int
	largeBytes  int
	state       writerState
	status      int
	wroteHeader bool
	hijacked    bool
	buf         []byte
	cw          compressingWriter
	pool        *sync.Pool
}

func (g *gzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	// Informational responses (1xx) are written immediately and do not finalize
	// the main response.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		g.w.WriteHeader(code)
		return
	}
	g.status = code
	g.wroteHeader = true

	if g.state != stateUndecided {
		g.w.WriteHeader(code)
		return
	}
	if g.mustPassThroughBeforeBody() {
		_ = g.commitPassThrough()
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if g.state == stateCompressed {
		return g.cw.Write(p)
	}
	if g.state == statePassThrough {
		return g.w.Write(p)
	}
	if !g.wroteHeader {
		g.status = http.StatusOK
		g.wroteHeader = true
	}
	if g.mustPassThroughBeforeBody() {
		if err := g.commitPassThrough(); err != nil {
			return 0, err
		}
		return g.w.Write(p)
	}
	if len(g.buf)+len(p) < g.minBytes {
		g.buf = append(g.buf, p...)
		return len(p), nil
	}
	// We have enough bytes to decide whether to compress.
	if err := g.decideWithExtra(p); err != nil {
		return 0, err
	}
	if g.state == stateCompressed {
		if len(g.buf) > 0 {
			if _, err := g.cw.Write(g.buf); err != nil {
				g.buf = g.buf[:0]
				return 0, err
			}
			g.buf = g.buf[:0]
		}
		return g.cw.Write(p)
	}
	if len(g.buf) > 0 {
		if _, err := g.w.Write(g.buf); err != nil {
			g.buf = g.buf[:0]
			return 0, err
		}
		g.buf = g.buf[:0]
	}
	return g.w.Write(p)
}

func (g *gzipResponseWriter) mustPassThroughBeforeBody() bool {
	if g.status == http.StatusNoContent || g.status == http.StatusNotModified || g.status == http.StatusSwitchingProtocols {
		return true
	}
	h := g.w.Header()
	if h.Get("Content-Encoding") != "" {
		return true
	}
	if ct := h.Get("Content-Type"); ct != "" && !IsCompressibleContentType(ct) {
		return true
	}
	if cl := strings.TrimSpace(h.Get("Content-Length")); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n >= 0 && n < int64(g.minBytes) {
			return true
		}
	}
	return false
}

func (g *gzipResponseWriter) acquireWriter(sizeHint int64) (compressingWriter, *sync.Pool) {
	large := sizeHint >= int64(g.largeBytes)
	switch g.encoding {
	case EncodingZstd:
		pool := &zstdFastWriterPool
		if large {
			pool = &zstdBetterWriterPool
		}
		if v := pool.Get(); v != nil {
			if zw, ok := v.(*zstd.Encoder); ok && zw != nil {
				return zw, pool
			}
		}
		return nil, nil
	case EncodingBr:
		pool := &brotliFastWriterPool
		if large {
			pool = &brotliBetterWriterPool
		}
		return pool.Get().(*brotli.Writer), pool
	case EncodingGzip:
		pool := &gzipWriterPool
		return pool.Get().(*kgzip.Writer), pool
	default:
		return nil, nil
	}
}

func (g *gzipResponseWriter) decideWithExtra(extra []byte) error {
	h := g.w.Header()
	ct := h.Get("Content-Type")
	if ct == "" {
		sample := g.buf
		if len(sample) == 0 {
			sample = extra
		} else if len(sample) < 512 && len(extra) > 0 {
			var scratch [512]byte
			n := copy(scratch[:], sample)
			n += copy(scratch[n:], extra)
			sample = scratch[:n]
		}
		ct = http.DetectContentType(sample)
		if IsCompressibleContentType(ct) {
			h.Set("Content-Type", ct)
		}
	}
	if !IsCompressibleContentType(ct) {
		return g.commitPassThrough()
	}
	addVaryAcceptEncoding(h)
	sizeHint := int64(len(g.buf) + len(extra))
	if cl := strings.TrimSpace(h.Get("Content-Length")); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n > sizeHint {
			sizeHint = n
		}
	}
	cw, pool := g.acquireWriter(sizeHint)
	if cw == nil {
		return g.commitPassThrough()
	}
	h.Del("Content-Length")
	h.Set("Content-Encoding", g.encoding)

	cw.Reset(g.w)
	g.cw = cw
	g.pool = pool
	g.state = stateCompressed
	g.w.WriteHeader(g.status)
	return nil
}

func (g *gzipResponseWriter) commitPassThrough() error {
	if g.state != stateUndecided {
		return nil
	}
	g.state = statePassThrough
	if g.status == 0 {
		g.status = http.StatusOK
	}
	if ct := g.w.Header().Get("Content-Type"); IsCompressibleContentType(ct) {
		addVaryAcceptEncoding(g.w.Header())
	}
	g.w.WriteHeader(g.status)
	if len(g.buf) > 0 {
		_, err := g.w.Write(g.buf)
		g.buf = g.buf[:0]
		return err
	}
	return nil
}

func (g *gzipResponseWriter) Flush() {
	if g.state == stateUndecided {
		// Streaming handlers that flush early (SSE, chunked token streams) must
		// never be delayed by compression buffering.
		if !g.wroteHeader {
			g.status = http.StatusOK
			g.wroteHeader = true
		}
		_ = g.commitPassThrough()
	}
	if g.state == stateCompressed && g.cw != nil {
		_ = g.cw.Flush()
	}
	if f, ok := g.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := g.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	g.hijacked = true
	return hj.Hijack()
}

// Unwrap lets http.NewResponseController reach the underlying ResponseWriter
// for SetWriteDeadline / SetReadDeadline and similar per-request controls.
func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *gzipResponseWriter) closeAndPut() {
	if !g.hijacked {
		if g.state == stateCompressed && g.cw != nil {
			_ = g.cw.Close()
			g.cw.Reset(io.Discard)
			if g.pool != nil {
				g.pool.Put(g.cw)
			}
		} else if g.state == stateUndecided && (g.wroteHeader || len(g.buf) > 0) {
			_ = g.commitPassThrough()
		}
	}
	g.w = nil
	g.encoding = ""
	g.cw = nil
	g.pool = nil
	if cap(g.buf) > maxPooledBufCap {
		g.buf = nil
	} else {
		g.buf = g.buf[:0]
	}
	responseWriterPool.Put(g)
}

// varyResponseWriter adds Vary: Accept-Encoding to compressible responses when
// the client does not accept a supported encoding, so shared caches do not
// serve an uncompressed representation to compression-capable clients.
type varyResponseWriter struct {
	w           http.ResponseWriter
	wroteHeader bool
}

func (v *varyResponseWriter) Header() http.Header {
	return v.w.Header()
}

func (v *varyResponseWriter) WriteHeader(code int) {
	if v.wroteHeader {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		v.w.WriteHeader(code)
		return
	}
	v.wroteHeader = true
	if code != http.StatusNoContent && code != http.StatusNotModified && code != http.StatusSwitchingProtocols {
		if h := v.w.Header(); h.Get("Content-Encoding") == "" && IsCompressibleContentType(h.Get("Content-Type")) {
			addVaryAcceptEncoding(h)
		}
	}
	v.w.WriteHeader(code)
}

func (v *varyResponseWriter) Write(p []byte) (int, error) {
	if !v.wroteHeader {
		if h := v.w.Header(); h.Get("Content-Type") == "" && h.Get("Content-Encoding") == "" && len(p) > 0 {
			if IsCompressibleContentType(http.DetectContentType(p)) {
				addVaryAcceptEncoding(h)
			}
		}
		v.WriteHeader(http.StatusOK)
	}
	return v.w.Write(p)
}

func (v *varyResponseWriter) Flush() {
	if !v.wroteHeader {
		v.WriteHeader(http.StatusOK)
	}
	if f, ok := v.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (v *varyResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := v.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hj.Hijack()
}

func (v *varyResponseWriter) Unwrap() http.ResponseWriter {
	return v.w
}

func addVaryAcceptEncoding(h http.Header) {
	for _, existing := range h.Values("Vary") {
		if headerHasToken(existing, "accept-encoding") {
			return
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

func headerHasToken(header, token string) bool {
	for rest := header; rest != ""; {
		var part string
		part, rest, _ = strings.Cut(rest, ",")
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

func acceptsEventStream(r *http.Request) bool {
	const sse = "text/event-stream"
	for _, val := range r.Header.Values("Accept") {
		if containsFoldASCII(val, sse) {
			return true
		}
	}
	return false
}

func containsFoldASCII(s, lowerSub string) bool {
	if len(lowerSub) == 0 {
		return true
	}
	if len(s) < len(lowerSub) {
		return false
	}
	limit := len(s) - len(lowerSub)
	for i := 0; i <= limit; i++ {
		if strings.EqualFold(s[i:i+len(lowerSub)], lowerSub) {
			return true
		}
	}
	return false
}
