package httpgzip

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ServeFile serves path using a pre-compressed sibling file (.zst, .br, or .gz)
// when available, fresh (modTime >= original modTime), smaller than the
// original, and accepted by the client's Accept-Encoding header.
//
// When no suitable pre-compressed sibling exists, it falls back to
// http.ServeFile (which the outer Middleware compresses dynamically).
func ServeFile(w http.ResponseWriter, r *http.Request, path string) {
	if r != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Range") == "" {
		if tryServePrecompressed(w, r, path) {
			return
		}
	}
	http.ServeFile(w, r, path)
}

func tryServePrecompressed(w http.ResponseWriter, r *http.Request, path string) bool {
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if !IsCompressibleContentType(ct) {
		return false
	}
	zstdQ, brQ, gzipQ, zstdSeen, gzipSeen, brSeen, wildcardQ, wildcardSeen := parseAcceptEncoding(r.Header.Values("Accept-Encoding"))
	effQ := func(seen bool, q float64) float64 {
		if seen {
			return q
		}
		if wildcardSeen {
			return wildcardQ
		}
		return 0
	}
	wantZstd := effQ(zstdSeen, zstdQ) > 0
	wantBr := effQ(brSeen, brQ) > 0
	wantGzip := effQ(gzipSeen, gzipQ) > 0
	if !wantZstd && !wantBr && !wantGzip {
		addVaryAcceptEncoding(w.Header())
		return false
	}
	origInfo, err := os.Stat(path)
	if err != nil || !origInfo.Mode().IsRegular() {
		return false
	}

	type candidate struct {
		encoding string
		ext      string
		ok       bool
	}
	candidates := []candidate{
		{EncodingZstd, ".zst", wantZstd},
		{EncodingBr, ".br", wantBr},
		{EncodingGzip, ".gz", wantGzip},
	}

	for _, c := range candidates {
		if !c.ok {
			continue
		}
		sidePath := path + c.ext
		sideInfo, err := os.Stat(sidePath)
		if err != nil || !sideInfo.Mode().IsRegular() {
			continue
		}
		if sideInfo.ModTime().Before(origInfo.ModTime()) {
			continue
		}
		if sideInfo.Size() >= origInfo.Size() {
			continue
		}
		f, err := os.Open(sidePath)
		if err != nil {
			continue
		}
		defer f.Close()

		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("Content-Encoding", c.encoding)
		addVaryAcceptEncoding(h)
		http.ServeContent(w, r, filepath.Base(path), origInfo.ModTime(), f)
		return true
	}

	addVaryAcceptEncoding(w.Header())
	return false
}
