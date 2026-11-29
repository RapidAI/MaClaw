package guiapp

import (
	"bytes"
	"net/http"
)

const fileCompanionWindowName = "file-companion"

// fileCompanionBootMiddleware injects the companion boot flag into the shell
// HTML served to the companion window. Main-window shell requests pass through.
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
		if r.Header.Get("x-wails-window-name") != fileCompanionWindowName {
			next.ServeHTTP(w, r)
			if r.Header.Get("x-wails-window-name") == "main" {
				app.mainWindowHTMLReady.Store(true)
			}
			return
		}
		cap := &fileCompanionHTMLCapture{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(cap, r)
		body := injectFileCompanionBootFlag(cap.buf.Bytes())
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
