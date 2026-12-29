//go:build windows

package webview

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/internal/webview2/pkg/edge"
)

const maxPreallocResponseBytes = 64 * 1024 * 1024

var _ http.ResponseWriter = &responseWriter{}

type responseWriter struct {
	req *request

	header      http.Header
	wroteHeader bool
	code        int
	body        *bytes.Buffer

	finished bool
}

func (rw *responseWriter) Header() http.Header {
	if rw.header == nil {
		rw.header = http.Header{}
	}
	return rw.header
}

// Note: this writer deliberately does not implement http.Flusher.
//
// Unlike the other platforms, Write accumulates into an in-memory buffer that
// is only handed to WebView2 in Finish, so there is no way to push bytes to
// the client mid-response. A no-op Flush would therefore claim a capability
// that does not exist and make http.ResponseController report success while
// nothing reaches the page. Leaving it unimplemented keeps
// ResponseController.Flush returning ErrNotSupported, which is the truth.
//
// This is also why a streaming response cannot work on Windows today,
// independently of anything WebView2 does.
func (rw *responseWriter) Write(buf []byte) (int, error) {
	if rw.finished {
		return 0, errResponseFinished
	}

	rw.WriteHeader(http.StatusOK)

	if len(buf) == 0 {
		return 0, nil
	}
	if rw.body == nil {
		rw.body = &bytes.Buffer{}
		if rw.header != nil {
			if cl := rw.header.Get("Content-Length"); cl != "" {
				if n, err := strconv.Atoi(cl); err == nil && n > len(buf) && n <= maxPreallocResponseBytes {
					rw.body.Grow(n)
				}
			}
		}
	}

	return rw.body.Write(buf)
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wroteHeader || rw.finished {
		return
	}
	rw.wroteHeader = true
	rw.code = code
}

func (rw *responseWriter) Finish() error {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusNotImplemented)
	}

	if rw.finished {
		return nil
	}
	rw.finished = true

	var errs []error

	code := rw.code
	if code == http.StatusNotModified {
		// WebView2 has problems when a request returns a 304 status code and the WebView2 is going to hang for other
		// requests including IPC calls.
		errs = append(errs, errors.New("AssetServer returned 304 - StatusNotModified which are going to hang WebView2, changed code to 505 - StatusInternalServerError"))
		code = http.StatusInternalServerError
	}

	// Build the native COM IStream on the worker goroutine before hopping onto
	// the Windows UI thread, avoiding a large memcpy stall inside invokeSync.
	// Clear rw.body immediately afterwards so GC can reclaim the Go buffer
	// without pinning both copies across the blocking UI-thread call.
	var stream *edge.IStream
	if rw.body != nil && rw.body.Len() > 0 {
		var err error
		stream, err = edge.CreateMemStream(rw.body.Bytes())
		rw.body = nil
		if err != nil {
			errs = append(errs, fmt.Errorf("Resp.CreateMemStream failed: %s", err))
			code = http.StatusInternalServerError
			if rw.header != nil {
				rw.header.Set("Cache-Control", "no-store")
			}
		} else if stream != nil {
			defer stream.Release()
		}
	} else {
		rw.body = nil
	}

	rw.req.invokeSync(func() {
		resp := rw.req.response

		hdrs, err := resp.GetHeaders()
		if err != nil {
			errs = append(errs, fmt.Errorf("Resp.GetHeaders failed: %s", err))
		} else {
			for k, v := range rw.header {
				if err := hdrs.AppendHeader(k, strings.Join(v, ",")); err != nil {
					errs = append(errs, fmt.Errorf("Resp.AppendHeader failed: %s", err))
				}
			}
			hdrs.Release()
		}

		if err := resp.PutStatusCode(code); err != nil {
			errs = append(errs, fmt.Errorf("Resp.PutStatusCode failed: %s", err))
		}

		if err := resp.PutContent(stream); err != nil {
			errs = append(errs, fmt.Errorf("Resp.PutContent failed: %s", err))
		}

		if err := rw.req.finishResponse(); err != nil {
			errs = append(errs, fmt.Errorf("Resp.finishResponse failed: %s", err))
		}
	})

	return combineErrs(errs)
}

func (rw *responseWriter) Code() int {
	return rw.code
}
