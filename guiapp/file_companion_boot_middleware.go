package guiapp

import (
	"bytes"
	"net/http"
)

const fileCompanionWindowName = "file-companion"

// skydiveWorkBootFlagMarker is the exact assignment script the injected
// shell carries. The idempotence check matches THIS string, never the bare
// __MACLAW_SKYDIVE_WORK__ token: index.html itself reads that token (the
// static splash skips the brand clip for this window), so a token-shaped
// guard would skip the injection and the card window would boot the whole
// workbench — the same failure the companion flag shipped (2026-12-08).
const skydiveWorkBootFlagMarker = "window.__MACLAW_SKYDIVE_WORK__=true</script>"

// fileCompanionBootMiddleware injects the companion boot flag into the shell
// HTML served to the companion window, and the skydive work-card flag into
// the shell served to the skydive-work window. Main-window shell requests
// pass through.
func fileCompanionBootMiddleware(app *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app == nil || !fileCompanionBootPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Query().Get("maclaw-window") == "main-pending" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>MaClaw</title><style>html,body{margin:0;background:#f3f5f7}</style></head><body></body></html>`))
			return
		}
		windowName := r.Header.Get("x-wails-window-name")
		if windowName != fileCompanionWindowName && windowName != skydiveWorkWindowName && windowName != skydiveTextInputWindowName && windowName != skydiveLabelWindowName && windowName != skydivePaintWindowName {
			next.ServeHTTP(w, r)
			if windowName == "main" {
				app.mainWindowHTMLReady.Store(true)
			}
			return
		}
		cap := &fileCompanionHTMLCapture{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(cap, r)
		var body []byte
		if windowName == skydiveWorkWindowName {
			body = injectSkydiveWorkBootFlag(cap.buf.Bytes())
		} else if windowName == skydiveTextInputWindowName {
			body = injectSkydiveTextInputBootFlag(cap.buf.Bytes())
		} else if windowName == skydiveLabelWindowName {
			body = injectSkydiveLabelBootFlag(cap.buf.Bytes())
		} else if windowName == skydivePaintWindowName {
			body = injectSkydivePaintBootFlag(cap.buf.Bytes())
		} else {
			body = injectFileCompanionBootFlag(cap.buf.Bytes())
		}
		if appearance, ok := app.readUIAppearance(); ok {
			body = injectFileCompanionAppearance(body, appearance)
		}
		header := w.Header()
		header.Del("Content-Length")
		w.WriteHeader(cap.code)
		_, _ = w.Write(body)
	})
}

func fileCompanionBootPath(path string) bool {
	switch path {
	case "/", "/index.html":
		return true
	default:
		return false
	}
}

type fileCompanionHTMLCapture struct {
	http.ResponseWriter
	buf  bytes.Buffer
	code int
}

func (c *fileCompanionHTMLCapture) WriteHeader(status int) {
	c.code = status
}

func (c *fileCompanionHTMLCapture) Write(p []byte) (int, error) {
	return c.buf.Write(p)
}

func fileCompanionAssetMiddleware(app *App, next http.Handler) http.Handler {
	return fileCompanionBootMiddleware(app, recordAudioAssetMiddleware(app, noStoreAssetMiddleware(next)))
}
