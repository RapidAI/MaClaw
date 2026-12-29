package guiapp

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
)

// recordAudioHTTPPath is the AssetServer route for true binary PCM append
// (no base64). Frontend: POST body = raw bytes, query session_id=.
const recordAudioHTTPPath = "/maclaw-record/v1/append"

// frontendAssetRequests counts every asset-server request served in this
// process. The paint watchdog uses it to tell a WebView2 GPU-compositor failure
// (blank window that requests nothing) apart from a merely slow machine (assets
// requested, paint still queued). Conflating the two would permanently disable
// GPU acceleration on the slow hardware that needs it most.
var frontendAssetRequests atomic.Int64

// frontendMainAssetRequests is the same count restricted to the MAIN window.
// The file companion and the Skydive work-card window share this asset server;
// their page loads must not look like main-window progress to the stuck-startup
// watchdog, or a wedged main WebView could never reach its retry/relaunch path
// while the companion or the prewarmed card is loading. Requests without the
// window-name header count as main (the main window always sends it; bare test
// requests do not).
var frontendMainAssetRequests atomic.Int64

// auxiliaryWindowName reports one of the secondary windows that share the
// main bundle but never own main-window readiness or the startup watchdog.
func auxiliaryWindowName(name string) bool {
	switch name {
	case fileCompanionWindowName,
		skydiveWorkWindowName,
		skydiveTextInputWindowName,
		skydiveLabelWindowName,
		skydivePaintWindowName:
		return true
	default:
		return false
	}
}

// recordAudioAssetMiddleware intercepts binary record append POSTs, then
// falls through to the next asset handler (frontend SPA / static files).
func recordAudioAssetMiddleware(app *App, next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	var assetLogN atomic.Int32
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req != nil && req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/maclaw-boot/ping") {
			if windowName := req.Header.Get("x-wails-window-name"); auxiliaryWindowName(windowName) {
				// The companion and the Skydive work card share this asset server
				// but have no main-window readiness: their html/react/input pings
				// must not flip App-global flags (the card window is prewarmed
				// hidden before the main window finishes loading) or start
				// main-only env/update/cloud-sync work.
				log.Printf("[boot-ping] err=none window=%s %s", windowName, req.URL.RawQuery)
				rw.WriteHeader(http.StatusNoContent)
				return
			}
			stage := strings.ToLower(strings.TrimSpace(req.URL.Query().Get("stage")))
			if stage != "input" {
				log.Printf("[boot-ping] err=none %s", req.URL.RawQuery)
			}
			if stage == "dom" {
				bootLog("dom %s", req.URL.RawQuery)
			} else if app != nil {
				if stage == "react" {
					app.markFrontendReactReady()
				} else if stage == "input" {
					// Input-liveness report from the frontend input watchdog
					// agent (frontend_input_watch.go). Unknown stage values
					// must still fall through to the html-ready default below,
					// so input is matched explicitly here.
					var ts int64
					if v, err := strconv.ParseInt(req.URL.Query().Get("ts"), 10, 64); err == nil {
						ts = v
					}
					noteFrontendInputEvent(ts)
					// Recent typed input-event timestamps for the click-latency
					// matcher (frontend_click_latency.go). Only pointer events
					// are forwarded: keyboard/mouse-move must not inflate click
					// latency. Bounded: the agent caps the list, and oversized
					// values are rejected here.
					if raw := req.URL.Query().Get("evts"); raw != "" {
						parts := strings.Split(raw, ",")
						if len(parts) > 16 {
							parts = parts[:16]
						}
						evts := make([]int64, 0, len(parts))
						for _, p := range parts {
							kind, millis, ok := strings.Cut(p, ":")
							if !ok || kind != "p" {
								continue
							}
							if v, err := strconv.ParseInt(millis, 10, 64); err == nil && v > 0 {
								evts = append(evts, v)
							}
						}
						noteFrontendPageEvents(evts)
					}
				} else if stage == "app" {
					bootLog("react App render ping")
				} else {
					app.markFrontendHTMLReady()
				}
			}
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		if req != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) &&
			strings.TrimSuffix(req.URL.Path, "/") == taskResultPreviewHTTPPath {
			handleTaskResultPreviewHTTP(app, rw, req)
			return
		}
		if app != nil && req != nil && req.Method == http.MethodPost &&
			strings.TrimSuffix(req.URL.Path, "/") == recordAudioHTTPPath {
			handleRecordAudioAppendHTTP(app, rw, req)
			return
		}
		// Cache headers are applied by noStoreAssetMiddleware downstream: hashed
		// build output is immutable, everything else stays no-store. Setting
		// them here would overwrite that decision for every asset.
		n := int32(0)
		if req != nil {
			n = assetLogN.Add(1)
			frontendAssetRequests.Add(1)
			if !auxiliaryWindowName(req.Header.Get("x-wails-window-name")) {
				frontendMainAssetRequests.Add(1)
			}
			if n <= 40 {
				log.Printf("[assets] start err=none %s %s", req.Method, req.URL.Path)
				rec := &assetStatusRecorder{ResponseWriter: rw, status: http.StatusOK}
				next.ServeHTTP(rec, req)
				log.Printf("[assets] done err=none %s %s -> %d", req.Method, req.URL.Path, rec.status)
				return
			}
		}
		next.ServeHTTP(rw, req)
	})
}

type assetStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *assetStatusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func handleRecordAudioAppendHTTP(app *App, rw http.ResponseWriter, req *http.Request) {
	// Bound body to chunk limit (+ small slack) before full read.
	req.Body = http.MaxBytesReader(rw, req.Body, int64(maxRecordedAudioChunkBytes)+1024)
	sessionID := strings.TrimSpace(req.URL.Query().Get("session_id"))
	if sessionID == "" {
		sessionID = strings.TrimSpace(req.Header.Get("X-Record-Session-Id"))
	}
	if sessionID == "" {
		http.Error(rw, "session_id required", http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) ||
			strings.Contains(err.Error(), "request body too large") ||
			strings.Contains(err.Error(), "http: request body too large") {
			http.Error(rw, "chunk too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(rw, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := app.appendRecordedAudioRaw(sessionID, raw); err != nil {
		status := http.StatusBadRequest
		low := strings.ToLower(err.Error())
		switch {
		case strings.Contains(low, "not found"):
			status = http.StatusNotFound
		case strings.Contains(low, "chunk too large"), strings.Contains(low, "too large"):
			status = http.StatusRequestEntityTooLarge
		case strings.Contains(low, "closed"):
			status = http.StatusConflict
		}
		if recordDetailEnabled() {
			log.Printf("[record-audio] http append fail session=%s status=%d err=%v", sessionID, status, err)
		}
		http.Error(rw, err.Error(), status)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}
